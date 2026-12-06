package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/msjurset/how/internal/ai"
	"github.com/msjurset/how/internal/config"
	"github.com/msjurset/how/internal/credentials"
	"github.com/msjurset/how/internal/sysctx"
)

var version = "0.3.0"

const maxStdinSampleBytes = 2048

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("how", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	configPath := fs.String("config", "", "Path to config file (default ~/.config/how/config.toml)")
	initConfig := fs.Bool("init-config", false, "Create default config file at ~/.config/how/config.toml")
	forceOverwrite := fs.Bool("force", false, "Overwrite existing config file when used with -init-config")
	authFlag := fs.Bool("auth", false, "Resolve and cache Gemini API key (or op:// reference) in system keychain")
	clearAuth := fs.Bool("clear-auth", false, "Remove cached Gemini API key from system keychain")
	modelFlag := fs.String("model", "", "Override the Gemini model for this query")
	researchFlag := fs.Bool("research", false, "Perform online search-grounded research instead of local-only mode")
	cmdOnly := fs.Bool("cmd", false, "Print only the generated command without prompting")
	noPrompt := fs.Bool("no-prompt", false, "Print output without interactive prompts")
	jsonOut := fs.Bool("json", false, "Output structured JSON")
	verbose := fs.Bool("v", false, "Show context summary, model used, and token counts")
	completion := fs.String("completion", "", "Print shell completion script (zsh or bash)")
	showVersion := fs.Bool("version", false, "Print version and exit")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: how [flags] <question or command>\n\n")
		fmt.Fprintf(os.Stderr, "Examples:\n")
		fmt.Fprintf(os.Stderr, "  how 'I want to list top 10 most recently modified directories'\n")
		fmt.Fprintf(os.Stderr, "  how list top 10 most recently modified directories\n")
		fmt.Fprintf(os.Stderr, "  how op\n")
		fmt.Fprintf(os.Stderr, "  how -research 'convert HEIC to AVIF in batch'\n\n")
		fmt.Fprintf(os.Stderr, "Flags:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if *showVersion {
		fmt.Printf("how %s\n", version)
		return 0
	}

	if *completion != "" {
		return printCompletion(*completion)
	}

	if *initConfig {
		p, err := config.WriteDefault(*configPath, *forceOverwrite)
		if err != nil {
			fmt.Fprintf(os.Stderr, "how: %v\n", err)
			return 1
		}
		fmt.Printf("Created config at %s\n", p)
		return 0
	}

	if *clearAuth {
		_ = credentials.Delete(credentials.DefaultKeyName)
		_ = credentials.Delete(credentials.OpRefKeyName)
		fmt.Println("Cleared cached API key from system keychain.")
		return 0
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "how: %v\n", err)
		return 1
	}

	if *authFlag {
		target := cfg.APIKey
		if fs.NArg() > 0 {
			target = strings.TrimSpace(fs.Arg(0))
		}
		if _, err := credentials.ResolveGeminiKey(target, true); err != nil {
			fmt.Fprintf(os.Stderr, "how: authentication failed: %v\n", err)
			return 1
		}
		fmt.Println("API key resolved and cached in system keychain.")
		return 0
	}

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		fs.Usage()
		return 2
	}

	apiKey, err := credentials.ResolveGeminiKey(cfg.APIKey, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "how: %v\n", err)
		fmt.Fprintf(os.Stderr, "Hint: run `how -init-config` to create %s\n", cfg.ConfigPath)
		return 1
	}

	primaryModel := cfg.Model
	researchModel := cfg.ResearchModel
	if *modelFlag != "" {
		primaryModel = *modelFlag
		researchModel = *modelFlag
	}

	ctx := context.Background()
	snap := sysctx.Collect(ctx, sysctx.Options{
		MaxDirEntries: cfg.MaxDirEntries,
		MaxPathTools:  cfg.MaxPathTools,
	})

	client := ai.NewClient(
		apiKey,
		primaryModel,
		cfg.FallbackModels,
		researchModel,
		cfg.MaxOutputTokens,
		time.Duration(cfg.TimeoutSeconds)*time.Second,
	)

	if *verbose {
		fmt.Fprintf(os.Stderr, "[context] os=%s/%s shell=%s cwd=%s tools=%d user + %d sys apps=%d\n",
			snap.OS, snap.Arch, snap.Shell, snap.CWD, len(snap.UserTools), len(snap.SystemTools), len(snap.Apps))
	}

	if *researchFlag {
		res, err := client.AskResearch(ctx, query, snap, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "how: research failed: %v\n", err)
			return 1
		}
		if *jsonOut {
			return writeJSON(res)
		}
		fmt.Println(res.Answer)
		if *verbose || cfg.ShowUsage {
			printUsage(res.Model, res.InputTokens, res.OutputTokens)
		}
		return 0
	}

	// Sample piped stdin (up to 2KB) if stdin is not a terminal
	pipedStdin := false
	stdinSample := ""
	if !isInteractiveStdin() {
		pipedStdin = true
		stdinSample = readStdinSample(os.Stdin, maxStdinSampleBytes)
	}

	// Single-token installed command, alias, or shell function detection (e.g. `how op` or `how mybrewapps`)
	singleCmdHelp := ""
	if !pipedStdin && !strings.ContainsAny(query, " \t\n") {
		if shellDef := strings.TrimSpace(os.Getenv("HOW_SINGLE_SHELL_DEF")); shellDef != "" {
			singleCmdHelp = shellDef
		} else if snap.IsToolAvailable(query) {
			singleCmdHelp = sysctx.InspectCommandHelp(ctx, query, 2048)
			if singleCmdHelp == "" {
				singleCmdHelp = "(installed on PATH; no --help text returned)"
			}
		}
	}

	resp, err := client.AskLocal(ctx, query, snap, singleCmdHelp, stdinSample)
	if err != nil {
		fmt.Fprintf(os.Stderr, "how: %v\n", err)
		return 1
	}

	if *jsonOut {
		return writeJSON(resp)
	}

	if *cmdOnly {
		if resp.Achievable && strings.TrimSpace(resp.Command) != "" {
			fmt.Println(resp.Command)
			return 0
		}
		if resp.MissingCapabilities != "" {
			fmt.Fprintf(os.Stderr, "how: %s\n", resp.MissingCapabilities)
		} else {
			fmt.Fprintf(os.Stderr, "how: no runnable command produced\n")
		}
		return 1
	}

	color := useColor()

	if !resp.Achievable {
		renderUnavailable(resp, color)
		if *verbose || cfg.ShowUsage {
			printUsage(resp.Model, resp.InputTokens, resp.OutputTokens)
		}
		if *noPrompt {
			return 1
		}
		promptIn, closePrompt := openPromptInput(pipedStdin)
		if promptIn == nil {
			return 1
		}
		defer closePrompt()
		if promptYesNo(promptIn, "Research online for options and instructions? [y/N]: ") {
			fmt.Fprintln(os.Stderr, "")
			res, err := client.AskResearch(ctx, query, snap, resp.MissingCapabilities)
			if err != nil {
				fmt.Fprintf(os.Stderr, "how: online research failed: %v\n", err)
				return 1
			}
			fmt.Println(res.Answer)
			if *verbose || cfg.ShowUsage {
				printUsage(res.Model, res.InputTokens, res.OutputTokens)
			}
		}
		return 0
	}

	if resp.Mode == "explainer" || strings.TrimSpace(resp.Command) == "" {
		renderExplainer(resp, color)
		if *verbose || cfg.ShowUsage {
			printUsage(resp.Model, resp.InputTokens, resp.OutputTokens)
		}
		return 0
	}

	renderAction(resp, color)
	if *verbose || cfg.ShowUsage {
		printUsage(resp.Model, resp.InputTokens, resp.OutputTokens)
	}

	if *noPrompt {
		return 0
	}

	promptIn, closePrompt := openPromptInput(pipedStdin)
	if promptIn == nil {
		return 0
	}
	defer closePrompt()

	if mutatesShellState(resp.Command) {
		fmt.Fprintf(os.Stderr, "%sNote: this command modifies shell state — press 'c' to copy or 'e' to edit on your prompt.%s\n",
			ansi(color, "33"), ansi(color, "0"))
	}

	cmdText := strings.TrimSpace(resp.Command)
	for {
		choice := promptAction(promptIn, !pipedStdin)
		switch choice {
		case "y":
			if logPath := strings.TrimSpace(os.Getenv("HOW_EXEC_LOG")); logPath != "" {
				_ = os.WriteFile(logPath, []byte(cmdText), 0o600)
			}
			return executeCommand(snap.Shell, cmdText)
		case "c":
			if err := copyToClipboard(cmdText); err != nil {
				fmt.Fprintf(os.Stderr, "how: clipboard copy failed: %v\n", err)
				return 1
			}
			fmt.Println("Copied command to clipboard.")
			return 0
		case "e":
			// If invoked via the Zsh wrapper, push straight to Zsh's input buffer (`print -z`).
			if editLog := strings.TrimSpace(os.Getenv("HOW_EDIT_LOG")); editLog != "" {
				_ = os.WriteFile(editLog, []byte(cmdText), 0o600)
				return 0
			}
			edited, err := editInExternalEditor(cmdText)
			if err != nil {
				fmt.Fprintf(os.Stderr, "how: edit failed: %v\n", err)
				return 1
			}
			if edited == "" {
				return 0
			}
			cmdText = edited
			fmt.Printf("\n%s%s%s\n\n", ansi(color, "1;36"), cmdText, ansi(color, "0"))
		default:
			return 0
		}
	}
}

func renderAction(resp ai.LocalResponse, color bool) {
	fmt.Println(strings.TrimSpace(resp.Explanation))
	fmt.Println()
	fmt.Println(highlightCommand(strings.TrimSpace(resp.Command), color))
	if len(resp.ToolsUsed) > 0 {
		fmt.Printf("%sTools: %s%s\n", ansi(color, "2"), strings.Join(resp.ToolsUsed, ", "), ansi(color, "0"))
	}
	for _, c := range resp.Caveats {
		c = strings.TrimSpace(c)
		if c != "" {
			fmt.Printf("%sWarning: %s%s\n", ansi(color, "33"), c, ansi(color, "0"))
		}
	}
	fmt.Println()
}

// highlightCommand applies lightweight ANSI syntax highlighting to shell commands
// and embedded YAML/JSON heredoc blocks when color is enabled.
func highlightCommand(cmd string, color bool) string {
	if !color {
		return cmd
	}
	lines := strings.Split(cmd, "\n")
	var out []string
	var delim string
	heredocLang := ""

	for _, line := range lines {
		if delim != "" {
			if strings.TrimSpace(line) == delim {
				out = append(out, ansi(true, "35")+line+ansi(true, "0"))
				delim = ""
				heredocLang = ""
				continue
			}
			switch heredocLang {
			case "yaml":
				out = append(out, highlightYAMLLine(line))
			case "json":
				out = append(out, highlightJSONLine(line))
			default:
				out = append(out, ansi(true, "32")+line+ansi(true, "0"))
			}
			continue
		}

		out = append(out, highlightShellLine(line))
		if idx := strings.Index(line, "<<"); idx >= 0 {
			rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line[idx+2:]), "-"))
			if rest != "" && !strings.HasPrefix(rest, "<") {
				tok := strings.Trim(strings.Fields(rest)[0], `"'`)
				if tok != "" {
					delim = tok
					lower := strings.ToLower(line)
					switch {
					case strings.Contains(lower, ".yaml") || strings.Contains(lower, ".yml"):
						heredocLang = "yaml"
					case strings.Contains(lower, ".json"):
						heredocLang = "json"
					default:
						heredocLang = "yaml"
					}
				}
			}
		}
	}
	return strings.Join(out, "\n")
}

func highlightShellLine(line string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "#") {
		return "\033[2m" + line + "\033[0m"
	}
	return "\033[1;36m" + line + "\033[0m"
}

func highlightYAMLLine(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return line
	}
	if strings.HasPrefix(trimmed, "#") {
		return "\033[2m" + line + "\033[0m"
	}
	// Preserve leading indentation
	leadLen := len(line) - len(strings.TrimLeft(line, " \t"))
	lead := line[:leadLen]
	rest := line[leadLen:]

	dashPrefix := ""
	if strings.HasPrefix(rest, "- ") {
		dashPrefix = "\033[35m-\033[0m "
		rest = rest[2:]
	}

	if colon := strings.IndexByte(rest, ':'); colon > 0 && (colon+1 == len(rest) || rest[colon+1] == ' ') {
		key := rest[:colon]
		val := rest[colon+1:]
		coloredVal := colorYAMLValue(val)
		return lead + dashPrefix + "\033[36m" + key + "\033[0m:" + coloredVal
	}
	return lead + dashPrefix + colorYAMLValue(rest)
}

func colorYAMLValue(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return val
	}
	// Inline comment
	comment := ""
	if idx := strings.Index(val, " #"); idx >= 0 {
		comment = "\033[2m" + val[idx:] + "\033[0m"
		val = val[:idx]
		trimmed = strings.TrimSpace(val)
	}
	leadSpace := ""
	if strings.HasPrefix(val, " ") {
		leadSpace = " "
	}
	switch {
	case trimmed == "true" || trimmed == "false" || trimmed == "null":
		return leadSpace + "\033[33m" + trimmed + "\033[0m" + comment
	case strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]"):
		return leadSpace + "\033[32m" + trimmed + "\033[0m" + comment
	default:
		return leadSpace + "\033[32m" + trimmed + "\033[0m" + comment
	}
}

func highlightJSONLine(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return line
	}
	if colon := strings.Index(line, `":`); colon > 0 {
		return "\033[36m" + line[:colon+1] + "\033[0m:" + "\033[32m" + line[colon+2:] + "\033[0m"
	}
	return "\033[32m" + line + "\033[0m"
}

func renderExplainer(resp ai.LocalResponse, color bool) {
	fmt.Println(strings.TrimSpace(resp.Explanation))
	if len(resp.Examples) > 0 {
		fmt.Printf("\n%sExamples:%s\n", ansi(color, "1"), ansi(color, "0"))
		for _, ex := range resp.Examples {
			ex = strings.TrimSpace(ex)
			if ex != "" {
				fmt.Printf("  %s%s%s\n", ansi(color, "36"), ex, ansi(color, "0"))
			}
		}
	}
	for _, c := range resp.Caveats {
		c = strings.TrimSpace(c)
		if c != "" {
			fmt.Printf("\n%sNote: %s%s\n", ansi(color, "33"), c, ansi(color, "0"))
		}
	}
}

func renderUnavailable(resp ai.LocalResponse, color bool) {
	fmt.Printf("%sNot achievable with currently installed local tools.%s\n", ansi(color, "1;33"), ansi(color, "0"))
	if resp.MissingCapabilities != "" {
		fmt.Println(strings.TrimSpace(resp.MissingCapabilities))
	}
	if resp.Explanation != "" && resp.Explanation != resp.MissingCapabilities {
		fmt.Println(strings.TrimSpace(resp.Explanation))
	}
	if len(resp.ExternalOptions) > 0 {
		fmt.Printf("\n%sExternal options:%s\n", ansi(color, "1"), ansi(color, "0"))
		for _, opt := range resp.ExternalOptions {
			fmt.Printf("  - %s%s%s: %s\n", ansi(color, "1;36"), opt.Name, ansi(color, "0"), opt.Description)
			if opt.Install != "" {
				fmt.Printf("    %sInstall: %s%s\n", ansi(color, "2"), opt.Install, ansi(color, "0"))
			}
		}
	}
	fmt.Println()
}

func promptAction(in io.Reader, allowRun bool) string {
	reader := bufio.NewReader(in)
	for {
		if allowRun {
			fmt.Fprint(os.Stderr, "Run command? [y/n/c/e] (c=copy, e=edit, default n): ")
		} else {
			fmt.Fprint(os.Stderr, "Action? [c/e/n] (c=copy, e=edit, default n): ")
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			return "n"
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		switch ans {
		case "", "n", "no":
			return "n"
		case "y", "yes":
			if allowRun {
				return "y"
			}
			fmt.Fprintln(os.Stderr, "Cannot run directly because stdin was piped; choose c (copy), e (edit), or n (cancel).")
		case "c", "copy":
			return "c"
		case "e", "edit":
			return "e"
		default:
			if allowRun {
				fmt.Fprintln(os.Stderr, "Please enter y (run), n (cancel), c (copy), or e (edit).")
			} else {
				fmt.Fprintln(os.Stderr, "Please enter c (copy), e (edit), or n (cancel).")
			}
		}
	}
}

func promptYesNo(in io.Reader, prompt string) bool {
	fmt.Fprint(os.Stderr, prompt)
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

// openPromptInput returns a reader for interactive prompts. If stdin was piped,
// it opens /dev/tty so the user can still interactively choose c/e/n.
func openPromptInput(pipedStdin bool) (io.Reader, func()) {
	if !pipedStdin {
		return os.Stdin, func() {}
	}
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return nil, func() {}
	}
	return tty, func() { _ = tty.Close() }
}

func readStdinSample(r io.Reader, maxBytes int64) string {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil || len(data) == 0 {
		return ""
	}
	truncated := false
	if int64(len(data)) > maxBytes {
		data = data[:maxBytes]
		truncated = true
	}
	text := strings.TrimSpace(string(data))
	if truncated && text != "" {
		text += "\n... (truncated)"
	}
	return text
}

func editInExternalEditor(initial string) (string, error) {
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if editor == "" {
		editor = "vi"
	}

	tmp, err := os.CreateTemp("", "how-edit-*.sh")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.WriteString(initial + "\n"); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], tmpPath)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}

	edited, err := os.ReadFile(tmpPath)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(edited)), nil
}

func executeCommand(shell, command string) int {
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell, "-c", command)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "how: execution failed: %v\n", err)
		return 1
	}
	return 0
}

func copyToClipboard(text string) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("pbcopy")
	} else {
		for _, candidate := range [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
		} {
			if _, err := exec.LookPath(candidate[0]); err == nil {
				cmd = exec.Command(candidate[0], candidate[1:]...)
				break
			}
		}
	}
	if cmd == nil {
		return fmt.Errorf("no clipboard utility found (pbcopy, wl-copy, xclip, or xsel)")
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func mutatesShellState(command string) bool {
	trimmed := strings.TrimSpace(command)
	for _, prefix := range []string{"cd ", "export ", "unset ", "alias ", "unalias ", "source ", ". "} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return trimmed == "cd"
}

func printUsage(model string, inTok, outTok int) {
	fmt.Fprintf(os.Stderr, "[model=%s tokens=%d in / %d out]\n", model, inTok, outTok)
}

func writeJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "how: encoding json: %v\n", err)
		return 1
	}
	return 0
}

func isInteractiveStdin() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func useColor() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func ansi(enabled bool, code string) string {
	if !enabled {
		return ""
	}
	return "\033[" + code + "m"
}
