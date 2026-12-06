package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/msjurset/how/internal/sysctx"
)

// ExternalOption describes a non-installed tool or approach suggested when a task
// cannot be completed with currently installed local tools.
type ExternalOption struct {
	Name        string `json:"name"`
	Install     string `json:"install,omitempty"`
	Description string `json:"description"`
}

// LocalResponse is the structured answer returned for a local `how` query.
type LocalResponse struct {
	Mode                string           `json:"mode"` // "action" or "explainer"
	Achievable          bool             `json:"achievable"`
	Explanation         string           `json:"explanation"`
	Command             string           `json:"command,omitempty"`
	Examples            []string         `json:"examples,omitempty"`
	ToolsUsed           []string         `json:"tools_used,omitempty"`
	Caveats             []string         `json:"caveats,omitempty"`
	MissingCapabilities string           `json:"missing_capabilities,omitempty"`
	ExternalOptions     []ExternalOption `json:"external_options,omitempty"`

	// Metadata populated by the client (not part of the model JSON output).
	Model        string   `json:"model,omitempty"`
	InputTokens  int      `json:"input_tokens,omitempty"`
	OutputTokens int      `json:"output_tokens,omitempty"`
	MissingTools []string `json:"missing_tools,omitempty"`
}

// ResearchResponse holds the search-grounded online research answer.
type ResearchResponse struct {
	Answer       string `json:"answer"`
	Model        string `json:"model,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
}

// Client talks to the Gemini REST API with fast model failover and zero external dependencies.
type Client struct {
	APIKey          string
	ModelChain      []string
	ResearchChain   []string
	MaxOutputTokens int
	Timeout         time.Duration
	HTTPClient      *http.Client
	BaseURL         string
}

// NewClient creates a Client with sensible defaults.
func NewClient(apiKey, primaryModel string, fallbacks []string, researchModel string, maxTokens int, timeout time.Duration) *Client {
	chain := buildModelChain(primaryModel, fallbacks)
	resChain := buildModelChain(researchModel, fallbacks)
	if maxTokens <= 0 {
		maxTokens = 2048
	}
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	return &Client{
		APIKey:          apiKey,
		ModelChain:      chain,
		ResearchChain:   resChain,
		MaxOutputTokens: maxTokens,
		Timeout:         timeout,
		HTTPClient:      &http.Client{},
		BaseURL:         "https://generativelanguage.googleapis.com/v1beta/models",
	}
}

func buildModelChain(primary string, fallbacks []string) []string {
	seen := make(map[string]bool)
	var out []string
	if primary = strings.TrimSpace(primary); primary != "" {
		seen[primary] = true
		out = append(out, primary)
	}
	for _, m := range fallbacks {
		m = strings.TrimSpace(m)
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

// AskLocal answers a user query strictly using locally available tools and context.
// If singleCmdHelp is non-empty, the query is a single-command explainer (e.g. `how op`),
// so a lean prompt is sent to minimize token usage.
// If stdinSample is non-empty, it provides a bounded sample of piped stdin data so the
// model can tailor a filter/pipeline command (e.g. jq, awk, sed, rg) to the exact format.
// For action commands, it verifies every binary against snap and performs one automatic
// corrective retry if the model references an uninstalled tool.
func (c *Client) AskLocal(ctx context.Context, query string, snap sysctx.Snapshot, singleCmdHelp, stdinSample string) (LocalResponse, error) {
	systemPrompt := buildLocalSystemPrompt(singleCmdHelp != "", stdinSample != "")
	userPrompt := buildLocalUserPrompt(query, snap, singleCmdHelp, stdinSample)

	resp, err := c.callLocalJSON(ctx, systemPrompt, userPrompt)
	if err != nil {
		return LocalResponse{}, err
	}

	// Verify locally that every tool in an achievable action command is actually installed.
	if resp.Achievable && resp.Mode == "action" && strings.TrimSpace(resp.Command) != "" {
		missing := snap.FindMissingTools(resp.Command, resp.ToolsUsed)
		if len(missing) > 0 {
			// Perform one corrective retry instructing the model not to use the missing tools.
			retryPrompt := userPrompt + fmt.Sprintf(
				"\n\nCORRECTION REQUIRED: Your previous command (%q) referenced tools that are NOT installed on this system: %s. "+
					"Rewrite the solution using ONLY tools explicitly listed as installed (or shell builtins), "+
					"or set achievable=false and list external_options if it genuinely cannot be done locally.",
				resp.Command, strings.Join(missing, ", "),
			)
			retryResp, retryErr := c.callLocalJSON(ctx, systemPrompt, retryPrompt)
			if retryErr == nil {
				resp = retryResp
				if resp.Achievable && resp.Mode == "action" && strings.TrimSpace(resp.Command) != "" {
					resp.MissingTools = snap.FindMissingTools(resp.Command, resp.ToolsUsed)
					if len(resp.MissingTools) > 0 {
						resp.Achievable = false
						resp.MissingCapabilities = fmt.Sprintf(
							"Required tool(s) not installed locally: %s.",
							strings.Join(resp.MissingTools, ", "),
						)
					}
				}
			} else {
				resp.MissingTools = missing
			}
		}
	}

	return resp, nil
}

// AskResearch performs a Google Search-grounded query for external tools and instructions
// when a task cannot be accomplished locally (or when explicitly requested via -research).
func (c *Client) AskResearch(ctx context.Context, query string, snap sysctx.Snapshot, missingReason string) (ResearchResponse, error) {
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "The user is on %s %s (%s) using %s.\n", snap.OS, snap.OSVersion, snap.Arch, snap.Shell)
	fmt.Fprintf(&prompt, "Task: %s\n", query)
	if missingReason != "" {
		fmt.Fprintf(&prompt, "Local gap: %s\n", missingReason)
	}
	prompt.WriteString("\nResearch the best practical ways to accomplish this on their platform.\n")
	prompt.WriteString("Include:\n")
	prompt.WriteString("1. Top 2-3 recommended tools or native approaches (preferring Homebrew on macOS when applicable).\n")
	prompt.WriteString("2. Exact install command and usage example for the best option.\n")
	prompt.WriteString("Keep the response concise, well-formatted for a terminal (plain text, no heavy markdown tables), and directly actionable.")

	var lastErr error
	for _, model := range c.ResearchChain {
		reqBody := map[string]any{
			"contents": []map[string]any{
				{"parts": []map[string]string{{"text": prompt.String()}}},
			},
			"tools": []map[string]any{
				{"google_search": map[string]any{}},
			},
			"generationConfig": c.genConfig(model, false),
		}
		text, inTok, outTok, err := c.doGenerate(ctx, model, reqBody)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", model, err)
			continue
		}
		return ResearchResponse{
			Answer:       strings.TrimSpace(text),
			Model:        model,
			InputTokens:  inTok,
			OutputTokens: outTok,
		}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no research models configured")
	}
	return ResearchResponse{}, lastErr
}

func (c *Client) callLocalJSON(ctx context.Context, systemPrompt, userPrompt string) (LocalResponse, error) {
	var lastErr error
	for _, model := range c.ModelChain {
		reqBody := map[string]any{
			"systemInstruction": map[string]any{
				"parts": []map[string]string{{"text": systemPrompt}},
			},
			"contents": []map[string]any{
				{"parts": []map[string]string{{"text": userPrompt}}},
			},
			"generationConfig": c.genConfig(model, true),
		}

		text, inTok, outTok, err := c.doGenerate(ctx, model, reqBody)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", model, err)
			continue
		}

		parsed, parseErr := parseLocalResponse(text)
		if parseErr != nil {
			lastErr = fmt.Errorf("%s: parsing response: %w", model, parseErr)
			continue
		}
		parsed.Model = model
		parsed.InputTokens = inTok
		parsed.OutputTokens = outTok
		return parsed, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no models configured")
	}
	return LocalResponse{}, lastErr
}

func (c *Client) genConfig(model string, jsonMode bool) map[string]any {
	cfg := map[string]any{
		"maxOutputTokens": c.MaxOutputTokens,
		"temperature":     0.2,
	}
	if jsonMode {
		cfg["responseMimeType"] = "application/json"
		cfg["responseSchema"] = localResponseSchema()
	}
	if strings.Contains(model, "gemini-4-") {
		cfg["thinkingConfig"] = map[string]any{
			"thinkingLevel": "LOW",
		}
	}
	return cfg
}

func (c *Client) doGenerate(parent context.Context, model string, reqBody map[string]any) (string, int, int, error) {
	ctx, cancel := context.WithTimeout(parent, c.Timeout)
	defer cancel()

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", 0, 0, err
	}

	url := fmt.Sprintf("%s/%s:generateContent?key=%s", c.BaseURL, model, c.APIKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", 0, 0, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", 0, 0, err
	}

	if resp.StatusCode != http.StatusOK {
		return "", 0, 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, extractAPIError(respBytes))
	}

	var gemResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(respBytes, &gemResp); err != nil {
		return "", 0, 0, fmt.Errorf("decoding response: %w", err)
	}
	if len(gemResp.Candidates) == 0 {
		return "", 0, 0, fmt.Errorf("empty candidates in response")
	}

	var out strings.Builder
	for _, p := range gemResp.Candidates[0].Content.Parts {
		if p.Thought {
			continue
		}
		out.WriteString(p.Text)
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", 0, 0, fmt.Errorf("empty text in response")
	}
	return text, gemResp.UsageMetadata.PromptTokenCount, gemResp.UsageMetadata.CandidatesTokenCount, nil
}

func extractAPIError(body []byte) string {
	var errResp struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &errResp) == nil && errResp.Error.Message != "" {
		return errResp.Error.Message
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

func parseLocalResponse(text string) (LocalResponse, error) {
	cleaned := strings.TrimSpace(text)
	// Strip markdown fences if a fallback model includes them
	if strings.HasPrefix(cleaned, "```") {
		if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
			cleaned = cleaned[idx+1:]
		}
		cleaned = strings.TrimSuffix(strings.TrimSpace(cleaned), "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	var res LocalResponse
	if err := json.Unmarshal([]byte(cleaned), &res); err != nil {
		return LocalResponse{}, err
	}
	if res.Mode == "" {
		if strings.TrimSpace(res.Command) != "" {
			res.Mode = "action"
		} else {
			res.Mode = "explainer"
		}
	}
	return res, nil
}

func buildLocalSystemPrompt(isCommandExplainer, hasStdinSample bool) string {
	if isCommandExplainer {
		return `You are "how", a concise terminal assistant explaining how an already-installed CLI command works on the user's machine.
Rules:
- Set mode="explainer" and achievable=true.
- Write a crisp, practical explanation of what the command does, its mental model, and most useful subcommands/flags for this OS and shell.
- Put 3-5 realistic, directly copyable usage examples in "examples" (each as "command  # short note").
- Leave "command" empty (this is a reference explainer, not a single command to execute right now).
- Keep the explanation concise and terminal-friendly (no markdown headers or tables).`
	}

	stdinRule := ""
	if hasStdinSample {
		stdinRule = "\n9. PIPED STDIN DATA: The user piped sample data into stdin. Produce a clean filter/pipeline command (using installed tools like jq, awk, sed, rg, cut, sort, python3, etc.) that reads from stdin and transforms/extracts from that exact format."
	}

	return `You are "how", a local-first terminal assistant that tells the user how to accomplish a task using ONLY tools, utilities, scripts, and files already installed on their machine.

STRICT RULES:
1. LOCAL-ONLY CONSTRAINT: You MUST ONLY construct commands using executables explicitly listed in the provided installed tools lists, standard shell builtins for the user's shell, or executable files present in CWD. NEVER suggest a command that relies on a program the user would have to download or install.
2. OS & SHELL ACCURACY: Match exact flags for the user's OS and shell (e.g., BSD stat/sed/find/ls on macOS vs GNU on Linux; zsh vs bash globbing/qualifiers).
3. RESPECT ACTIVE SHELL ALIASES: Check "Active Shell Aliases Shadowing PATH Commands". If a standard command is aliased to a different tool (e.g., ls=eza), NEVER pass flags that only work on the unaliased binary to the aliased name—either invoke the underlying tool directly (e.g., eza ...) or explicitly bypass the alias with "command <cmd>" (e.g., command ls ...) so the command works identically both via subshell execution and when copied/pasted into the user's interactive shell.
4. USE SESSION CONTEXT & PREFER CUSTOM TOOLS: Leverage the user's CWD, files in CWD, git branch, Makefile targets, package.json scripts, environment variables, and especially "Shell Aliases/Functions" when relevant. If the user has a custom installed tool listed in "Shell Aliases/Functions" that was built specifically for the requested task (e.g., watching/routing files, inspecting origins/timelines, managing dotfiles, anonymizing screenshots), prefer using or configuring that tool over cobbling together a raw shell loop.
5. HONESTY WHEN IMPOSSIBLE: If the task genuinely cannot be accomplished with the installed local tools (or if the user asked about a specific tool that is NOT installed), set achievable=false, leave "command" empty, explain what is missing in "missing_capabilities", and provide 2-3 practical "external_options" (name, install command, short description).
6. MODE SELECTION & SELF-CONTAINED COMMANDS:
   - Use mode="action" when the user wants to accomplish a concrete task (produce a complete, self-contained, ready-to-run shell command in "command", concise "explanation", and exact executable names in "tools_used").
   - SELF-CONTAINED REQUIREMENT: If the task requires creating or updating a config file (e.g. .sortie.yaml, Makefile, JSON/YAML config) AND running a tool, include BOTH steps in "command" using a clean heredoc (e.g. cat <<'EOF' > ~/Desktop/.sortie.yaml ... EOF && sortie watch ~/Desktop) so pressing 'y' actually performs the entire task end-to-end. Never say "manually add a rule to X" while putting only half the work in "command".
   - Use mode="explainer" when the user is asking how an installed command or concept works in general (produce a concise "explanation" and 3-5 practical "examples", leaving "command" empty).
7. SAFETY: If the command deletes/overwrites files, uses sudo, kills processes, or mutates system state, add a brief warning in "caveats".
8. CONCISENESS: Keep explanations crisp and terminal-friendly (plain text, no markdown fences or headers).` + stdinRule
}

func buildLocalUserPrompt(query string, snap sysctx.Snapshot, singleCmdHelp, stdinSample string) string {
	var b strings.Builder
	if singleCmdHelp != "" {
		fmt.Fprintf(&b, "OS: %s %s (%s)\nShell: %s\n", snap.OS, snap.OSVersion, snap.Arch, snap.Shell)
		fmt.Fprintf(&b, "Command to explain: %s\n\n", query)
		fmt.Fprintf(&b, "Output of `%s --help`:\n%s\n", query, singleCmdHelp)
		return b.String()
	}

	b.WriteString("=== LOCAL SYSTEM CONTEXT ===\n")
	b.WriteString(snap.FormatForPrompt())
	if stdinSample != "" {
		b.WriteString("\n=== PIPED STDIN SAMPLE ===\n")
		b.WriteString(stdinSample)
		b.WriteString("\n")
	}
	b.WriteString("\n=== USER REQUEST ===\n")
	b.WriteString(query)
	return b.String()
}

func localResponseSchema() map[string]any {
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"mode": map[string]any{
				"type": "STRING",
				"enum": []string{"action", "explainer"},
			},
			"achievable": map[string]any{
				"type": "BOOLEAN",
			},
			"explanation": map[string]any{
				"type": "STRING",
			},
			"command": map[string]any{
				"type": "STRING",
			},
			"examples": map[string]any{
				"type":  "ARRAY",
				"items": map[string]any{"type": "STRING"},
			},
			"tools_used": map[string]any{
				"type":  "ARRAY",
				"items": map[string]any{"type": "STRING"},
			},
			"caveats": map[string]any{
				"type":  "ARRAY",
				"items": map[string]any{"type": "STRING"},
			},
			"missing_capabilities": map[string]any{
				"type": "STRING",
			},
			"external_options": map[string]any{
				"type": "ARRAY",
				"items": map[string]any{
					"type": "OBJECT",
					"properties": map[string]any{
						"name":        map[string]any{"type": "STRING"},
						"install":     map[string]any{"type": "STRING"},
						"description": map[string]any{"type": "STRING"},
					},
					"required": []string{"name", "description"},
				},
			},
		},
		"required": []string{"mode", "achievable", "explanation"},
	}
}
