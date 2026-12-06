package sysctx

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Snapshot holds the local environment, directory, and installed tool inventory
// gathered for a single `how` invocation.
type Snapshot struct {
	OS              string            `json:"os"`
	OSVersion       string            `json:"os_version,omitempty"`
	Arch            string            `json:"arch"`
	Shell           string            `json:"shell"`
	User            string            `json:"user,omitempty"`
	CWD             string            `json:"cwd"`
	GitBranch       string            `json:"git_branch,omitempty"`
	DirEntries      []string          `json:"dir_entries,omitempty"`
	DirTotalCount   int               `json:"dir_total_count"`
	ProjectHints    []string          `json:"project_hints,omitempty"`
	EnvVars         map[string]string `json:"env_vars,omitempty"`
	RedactedEnvVars []string          `json:"redacted_env_vars,omitempty"`
	ShellContext    string            `json:"shell_context,omitempty"`
	ShadowAliases   []string          `json:"shadow_aliases,omitempty"`
	UserTools       []string          `json:"user_tools,omitempty"`
	SystemTools     []string          `json:"system_tools,omitempty"`
	Apps            []string          `json:"apps,omitempty"`
	ToolSet         map[string]bool   `json:"-"`
}

// Options bounds how much context is collected to keep token usage lean.
type Options struct {
	MaxDirEntries int
	MaxPathTools  int
}

// Collect gathers the local system snapshot concurrently.
func Collect(ctx context.Context, opts Options) Snapshot {
	if opts.MaxDirEntries <= 0 {
		opts.MaxDirEntries = 80
	}
	if opts.MaxPathTools <= 0 {
		opts.MaxPathTools = 1500
	}

	cwd, _ := os.Getwd()
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}

	snap := Snapshot{
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		Shell:   shell,
		User:    os.Getenv("USER"),
		CWD:     cwd,
		ToolSet: make(map[string]bool),
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	// 1. OS version
	wg.Add(1)
	go func() {
		defer wg.Done()
		ver := detectOSVersion(ctx)
		mu.Lock()
		snap.OSVersion = ver
		mu.Unlock()
	}()

	// 2. Directory entries & project hints
	wg.Add(1)
	go func() {
		defer wg.Done()
		entries, total := listDirectory(cwd, opts.MaxDirEntries)
		hints := detectProjectHints(cwd)
		mu.Lock()
		snap.DirEntries = entries
		snap.DirTotalCount = total
		snap.ProjectHints = hints
		mu.Unlock()
	}()

	// 3. Git branch (fast, 200ms timeout)
	wg.Add(1)
	go func() {
		defer wg.Done()
		branch := detectGitBranch(ctx, cwd)
		mu.Lock()
		snap.GitBranch = branch
		mu.Unlock()
	}()

	// 4. Safe environment variables
	wg.Add(1)
	go func() {
		defer wg.Done()
		safe, redacted, shellCtx := collectEnv()
		mu.Lock()
		snap.EnvVars = safe
		snap.RedactedEnvVars = redacted
		snap.ShellContext = shellCtx
		mu.Unlock()
	}()

	// 5. Installed PATH tools
	wg.Add(1)
	go func() {
		defer wg.Done()
		userTools, sysTools, toolSet := scanPathTools(opts.MaxPathTools)
		mu.Lock()
		snap.UserTools = userTools
		snap.SystemTools = sysTools
		snap.ToolSet = toolSet
		mu.Unlock()
	}()

	// 6. macOS /Applications
	if runtime.GOOS == "darwin" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apps := scanMacApps()
			mu.Lock()
			snap.Apps = apps
			mu.Unlock()
		}()
	}

	// 7. Interactive shell aliases that shadow $PATH commands (e.g. ls=eza).
	// If the Zsh wrapper already exported HOW_ALIASES, use it directly with zero subprocess cost.
	var rawAliases []string
	if envAliases := strings.TrimSpace(os.Getenv("HOW_ALIASES")); envAliases != "" {
		for _, l := range strings.Split(envAliases, "\n") {
			l = strings.TrimSpace(l)
			if l != "" && strings.Contains(l, "=") {
				rawAliases = append(rawAliases, l)
			}
		}
	} else {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rawAliases = collectShellAliases(ctx, shell)
		}()
	}

	wg.Wait()

	if len(rawAliases) > 0 {
		snap.ShadowAliases = filterShadowingAliases(rawAliases, snap.ToolSet)
	}
	if snap.ShellContext != "" {
		registerShellContextTools(snap.ShellContext, snap.ToolSet)
	}
	return snap
}

// FormatForPrompt renders a compact, token-efficient summary of the snapshot for the AI prompt.
func (s Snapshot) FormatForPrompt() string {
	var b strings.Builder

	fmt.Fprintf(&b, "OS: %s", s.OS)
	if s.OSVersion != "" {
		fmt.Fprintf(&b, " %s", s.OSVersion)
	}
	fmt.Fprintf(&b, " (%s)\n", s.Arch)
	fmt.Fprintf(&b, "Shell: %s\n", s.Shell)
	if s.User != "" {
		fmt.Fprintf(&b, "User: %s\n", s.User)
	}
	fmt.Fprintf(&b, "CWD: %s\n", s.CWD)
	if s.GitBranch != "" {
		fmt.Fprintf(&b, "Git Branch: %s\n", s.GitBranch)
	}

	if len(s.DirEntries) > 0 {
		fmt.Fprintf(&b, "CWD Contents (%d of %d): %s\n", len(s.DirEntries), s.DirTotalCount, strings.Join(s.DirEntries, ", "))
	} else {
		b.WriteString("CWD Contents: (empty)\n")
	}

	if len(s.ProjectHints) > 0 {
		fmt.Fprintf(&b, "Project Context: %s\n", strings.Join(s.ProjectHints, "; "))
	}

	if len(s.EnvVars) > 0 {
		keys := make([]string, 0, len(s.EnvVars))
		for k := range s.EnvVars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var pairs []string
		for _, k := range keys {
			pairs = append(pairs, fmt.Sprintf("%s=%s", k, s.EnvVars[k]))
		}
		fmt.Fprintf(&b, "Environment: %s\n", strings.Join(pairs, "; "))
	}

	if len(s.RedactedEnvVars) > 0 {
		fmt.Fprintf(&b, "Defined Secret Env Vars (values redacted): %s\n", strings.Join(s.RedactedEnvVars, ", "))
	}

	if s.ShellContext != "" {
		fmt.Fprintf(&b, "Shell Aliases/Functions:\n%s\n", s.ShellContext)
	}
	if len(s.ShadowAliases) > 0 {
		fmt.Fprintf(&b, "Active Shell Aliases Shadowing PATH Commands: %s\n", strings.Join(s.ShadowAliases, "; "))
	}

	if len(s.UserTools) > 0 {
		fmt.Fprintf(&b, "Installed User/Package Tools (%d): %s\n", len(s.UserTools), strings.Join(s.UserTools, ", "))
	}
	if len(s.SystemTools) > 0 {
		fmt.Fprintf(&b, "Installed System Tools (%d): %s\n", len(s.SystemTools), strings.Join(s.SystemTools, ", "))
	}
	if len(s.Apps) > 0 {
		fmt.Fprintf(&b, "Installed macOS Applications (%d): %s\n", len(s.Apps), strings.Join(s.Apps, ", "))
	}

	return b.String()
}

// InspectCommandHelp runs `<cmd> --help` with a short timeout and returns a
// bounded snippet (up to maxBytes) to ground single-command explainers like `how op`.
func InspectCommandHelp(ctx context.Context, name string, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = 2048
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	tctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(tctx, path, "--help")
	cmd.Env = append(os.Environ(), "PAGER=cat", "MANPAGER=cat", "NO_COLOR=1")
	out, _ := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if text == "" {
		return ""
	}
	if len(text) > maxBytes {
		text = text[:maxBytes] + "\n... (truncated)"
	}
	return text
}

// IsToolAvailable checks whether a binary or shell builtin is available locally.
func (s Snapshot) IsToolAvailable(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	if isShellBuiltin(name) {
		return true
	}
	if s.ToolSet != nil && s.ToolSet[name] {
		return true
	}
	// Relative or absolute executable path
	if strings.Contains(name, "/") {
		info, err := os.Stat(name)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return true
		}
		return false
	}
	if _, err := exec.LookPath(name); err == nil {
		return true
	}
	return false
}

// FindMissingTools verifies both the AI's declared tools_used list and executables
// parsed from the command string against locally installed tools.
func (s Snapshot) FindMissingTools(command string, declaredTools []string) []string {
	seen := make(map[string]bool)
	var missing []string

	check := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		// Strip leading backslash (e.g. \ls)
		name = strings.TrimPrefix(name, `\`)
		if !s.IsToolAvailable(name) {
			missing = append(missing, name)
		}
	}

	for _, t := range declaredTools {
		// Sometimes AI writes "python3 -m http.server" in tools_used; take first token.
		fields := strings.Fields(t)
		if len(fields) > 0 {
			check(fields[0])
		}
	}

	for _, bin := range ExtractCommandBinaries(command) {
		check(bin)
	}

	sort.Strings(missing)
	return missing
}

// ExtractCommandBinaries parses top-level executable names from a shell command line.
// It handles pipelines, logical operators, semicolons, env assignments, heredocs, and wrapper commands.
func ExtractCommandBinaries(cmd string) []string {
	cmd = stripHeredocBodies(cmd)
	tokens := splitShellTokens(cmd)
	var bins []string
	expectCmd := true

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "|" || tok == "||" || tok == "&&" || tok == ";" || tok == "\n" || tok == "&" {
			expectCmd = true
			continue
		}
		if !expectCmd {
			continue
		}
		// Skip redirections
		if strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "<") || strings.HasPrefix(tok, "2>") {
			continue
		}
		// Skip variable assignments like FOO=bar
		if isEnvAssignment(tok) {
			continue
		}
		// Skip subshell parens / braces / negation
		if tok == "(" || tok == "{" || tok == "!" {
			continue
		}
		// Skip shell control keywords
		if tok == "for" {
			// Skip loop variable name (e.g. `for f in ...`)
			if i+1 < len(tokens) {
				i++
			}
			expectCmd = false
			continue
		}
		if tok == "do" || tok == "then" || tok == "else" || tok == "elif" || tok == "if" || tok == "while" || tok == "until" || tok == "in" || tok == "fi" || tok == "done" {
			continue
		}
		// If token starts with $ (variable expansion), don't treat as literal binary
		if strings.HasPrefix(tok, "$") {
			expectCmd = false
			continue
		}
		// Handle wrappers that take another command as argument
		if tok == "sudo" || tok == "env" || tok == "command" || tok == "time" || tok == "nohup" || tok == "nice" {
			bins = append(bins, tok)
			// Skip wrapper flags (and flag arguments for flags that consume one)
			for i+1 < len(tokens) && strings.HasPrefix(tokens[i+1], "-") {
				flag := tokens[i+1]
				i++
				if wrapperFlagTakesArg(tok, flag) && i+1 < len(tokens) {
					i++
				}
			}
			expectCmd = true
			continue
		}
		if tok == "xargs" {
			bins = append(bins, tok)
			for i+1 < len(tokens) && strings.HasPrefix(tokens[i+1], "-") {
				flag := tokens[i+1]
				i++
				// Flags that consume the next arg (e.g., -I {}, -n 1, -P 4, -L 1)
				if (flag == "-I" || flag == "-n" || flag == "-P" || flag == "-L" || flag == "-d" || flag == "-J") && i+1 < len(tokens) {
					i++
				}
			}
			expectCmd = true
			continue
		}

		bins = append(bins, tok)
		expectCmd = false
	}
	return bins
}

// stripHeredocBodies removes lines inside <<EOF ... EOF heredoc blocks so
// embedded YAML/JSON/script content is not parsed as top-level shell binaries.
func stripHeredocBodies(cmd string) string {
	lines := strings.Split(cmd, "\n")
	var out []string
	var delim string
	for _, line := range lines {
		if delim != "" {
			if strings.TrimSpace(line) == delim {
				delim = ""
			}
			continue
		}
		out = append(out, line)
		if idx := strings.Index(line, "<<"); idx >= 0 {
			rest := strings.TrimSpace(line[idx+2:])
			rest = strings.TrimPrefix(rest, "-")
			rest = strings.TrimSpace(rest)
			if rest != "" && !strings.HasPrefix(rest, "<") {
				tok := strings.Fields(rest)[0]
				tok = strings.Trim(tok, `"'`)
				if tok != "" {
					delim = tok
				}
			}
		}
	}
	return strings.Join(out, "\n")
}

func wrapperFlagTakesArg(wrapper, flag string) bool {
	switch wrapper {
	case "sudo":
		switch flag {
		case "-u", "-g", "-C", "-h", "-p", "-r", "-t", "-U", "-D", "-T":
			return true
		}
	case "env":
		switch flag {
		case "-u", "-C", "-S":
			return true
		}
	case "nice":
		return flag == "-n"
	}
	return false
}

func splitShellTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && !inSingle {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble {
			switch c {
			case ' ', '\t':
				flush()
				continue
			case '\n', ';':
				flush()
				tokens = append(tokens, string(c))
				continue
			case '|', '&':
				flush()
				if i+1 < len(s) && s[i+1] == c {
					tokens = append(tokens, string([]byte{c, c}))
					i++
				} else {
					tokens = append(tokens, string(c))
				}
				continue
			case '(', ')', '{', '}':
				flush()
				tokens = append(tokens, string(c))
				continue
			}
		}
		cur.WriteByte(c)
	}
	flush()
	return tokens
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i, r := range name {
		if i == 0 && !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			return false
		}
		if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

var shellBuiltins = map[string]bool{
	".": true, ":": true, "[": true, "[[": true, "alias": true, "autoload": true,
	"bg": true, "bindkey": true, "break": true, "builtin": true, "case": true,
	"cd": true, "chdir": true, "command": true, "compdef": true, "continue": true,
	"declare": true, "dirs": true, "disown": true, "echo": true, "enable": true,
	"eval": true, "exec": true, "exit": true, "export": true, "false": true,
	"fc": true, "fg": true, "functions": true, "getopts": true, "hash": true,
	"history": true, "jobs": true, "kill": true, "let": true, "limit": true,
	"local": true, "logout": true, "noglob": true, "popd": true, "print": true,
	"printf": true, "pushd": true, "pwd": true, "read": true, "readonly": true,
	"rehash": true, "return": true, "set": true, "setopt": true, "shift": true,
	"shopt": true, "source": true, "suspend": true, "test": true, "time": true,
	"times": true, "trap": true, "true": true, "type": true, "typeset": true,
	"ulimit": true, "umask": true, "unalias": true, "unfunction": true,
	"unhash": true, "unlimit": true, "unset": true, "unsetopt": true,
	"wait": true, "whence": true, "where": true, "which": true, "zmodload": true,
}

func isShellBuiltin(name string) bool {
	return shellBuiltins[name]
}

func detectOSVersion(ctx context.Context) string {
	tctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if runtime.GOOS == "darwin" {
		if out, err := exec.CommandContext(tctx, "sw_vers", "-productVersion").Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	if out, err := exec.CommandContext(tctx, "uname", "-r").Output(); err == nil {
		return strings.TrimSpace(string(out))
	}
	return ""
}

func detectGitBranch(ctx context.Context, cwd string) string {
	tctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(tctx, "git", "-C", cwd, "rev-parse", "--abbrev-ref", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func listDirectory(dir string, maxEntries int) ([]string, int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0
	}
	total := len(entries)
	limit := total
	if limit > maxEntries {
		limit = maxEntries
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		e := entries[i]
		name := e.Name()
		if e.IsDir() {
			out = append(out, name+"/")
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode()&0o111 != 0 {
			out = append(out, name+"*")
		} else {
			out = append(out, name)
		}
	}
	return out, total
}

func detectProjectHints(cwd string) []string {
	var hints []string

	if _, err := os.Stat(filepath.Join(cwd, "go.mod")); err == nil {
		hints = append(hints, "Go project (go.mod)")
	}
	if _, err := os.Stat(filepath.Join(cwd, "Cargo.toml")); err == nil {
		hints = append(hints, "Rust project (Cargo.toml)")
	}
	if _, err := os.Stat(filepath.Join(cwd, "pyproject.toml")); err == nil {
		hints = append(hints, "Python project (pyproject.toml)")
	}
	if _, err := os.Stat(filepath.Join(cwd, "Dockerfile")); err == nil {
		hints = append(hints, "Dockerfile present")
	}
	if _, err := os.Stat(filepath.Join(cwd, "docker-compose.yml")); err == nil {
		hints = append(hints, "docker-compose.yml present")
	} else if _, err := os.Stat(filepath.Join(cwd, "compose.yaml")); err == nil {
		hints = append(hints, "compose.yaml present")
	}

	if targets := parseMakefileTargets(filepath.Join(cwd, "Makefile")); len(targets) > 0 {
		hints = append(hints, "Makefile targets: "+strings.Join(targets, ", "))
	}
	if scripts := parsePackageJSONScripts(filepath.Join(cwd, "package.json")); len(scripts) > 0 {
		hints = append(hints, "package.json scripts: "+strings.Join(scripts, ", "))
	}

	return hints
}

func parseMakefileTargets(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var targets []string
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if len(line) == 0 || line[0] == '\t' || line[0] == '#' || line[0] == '.' || line[0] == ' ' {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		// Ignore := variable assignments
		if colon+1 < len(line) && line[colon+1] == '=' {
			continue
		}
		name := strings.TrimSpace(line[:colon])
		if name == "" || strings.ContainsAny(name, " \t$=%") || seen[name] {
			continue
		}
		seen[name] = true
		targets = append(targets, name)
		if len(targets) >= 20 {
			break
		}
	}
	return targets
}

func parsePackageJSONScripts(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil || len(pkg.Scripts) == 0 {
		return nil
	}
	scripts := make([]string, 0, len(pkg.Scripts))
	for k := range pkg.Scripts {
		scripts = append(scripts, k)
	}
	sort.Strings(scripts)
	if len(scripts) > 20 {
		scripts = scripts[:20]
	}
	return scripts
}

var secretKeyFragments = []string{
	"KEY", "SECRET", "TOKEN", "PASS", "AUTH", "CRED", "PRIVATE",
	"COOKIE", "SESSION", "JWT", "BEARER", "API", "CERT", "SALT", "SIGN",
}

// interestingEnvAllowlist ensures high-signal env vars are always surfaced even if
// we cap total env vars sent to the prompt.
var interestingEnvAllowlist = map[string]bool{
	"EDITOR": true, "VISUAL": true, "PAGER": true, "LANG": true, "LC_ALL": true,
	"TERM": true, "TERM_PROGRAM": true, "HOME": true, "GOPATH": true, "GOROOT": true,
	"VIRTUAL_ENV": true, "CONDA_DEFAULT_ENV": true, "PYENV_VERSION": true,
	"NVM_DIR": true, "HOMEBREW_PREFIX": true, "DOCKER_HOST": true, "KUBECONFIG": true,
	"AWS_PROFILE": true, "AWS_REGION": true, "AWS_DEFAULT_REGION": true,
	"CLOUDSDK_CORE_PROJECT": true, "GOOGLE_CLOUD_PROJECT": true, "XDG_CONFIG_HOME": true,
	"TZ": true, "SSH_AUTH_SOCK": true, "JAVA_HOME": true, "CARGO_HOME": true,
}

func isSecretEnvName(name string) bool {
	upper := strings.ToUpper(name)
	for _, frag := range secretKeyFragments {
		if strings.Contains(upper, frag) {
			return true
		}
	}
	return false
}

func collectEnv() (map[string]string, []string, string) {
	safe := make(map[string]string)
	var redacted []string
	var shellCtx string

	for _, kv := range os.Environ() {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		k := kv[:eq]
		v := kv[eq+1:]

		if k == "HOW_SHELL_CONTEXT" {
			shellCtx = strings.TrimSpace(v)
			continue
		}
		if k == "HOW_ALIASES" || k == "HOW_SINGLE_SHELL_DEF" {
			continue
		}
		if k == "PATH" || k == "LS_COLORS" || k == "LSCOLORS" || strings.HasPrefix(k, "LESS_TERMCAP") {
			continue
		}
		if isSecretEnvName(k) {
			if v != "" {
				redacted = append(redacted, k)
			}
			continue
		}
		if interestingEnvAllowlist[k] {
			if len(v) > 160 {
				v = v[:157] + "..."
			}
			safe[k] = v
		}
	}
	sort.Strings(redacted)
	return safe, redacted, shellCtx
}

func isSystemPathDir(dir string) bool {
	clean := filepath.Clean(dir)
	switch clean {
	case "/bin", "/sbin", "/usr/bin", "/usr/sbin":
		return true
	}
	if strings.HasPrefix(clean, "/System/") || strings.HasPrefix(clean, "/Library/Apple/") {
		return true
	}
	return false
}

func scanPathTools(maxTools int) ([]string, []string, map[string]bool) {
	pathEnv := os.Getenv("PATH")
	dirs := filepath.SplitList(pathEnv)

	type dirResult struct {
		isSys bool
		tools []string
	}

	results := make([]dirResult, len(dirs))
	var wg sync.WaitGroup
	for i, d := range dirs {
		if d == "" {
			continue
		}
		wg.Add(1)
		go func(idx int, dir string) {
			defer wg.Done()
			entries, err := os.ReadDir(dir)
			if err != nil {
				return
			}
			var found []string
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasPrefix(name, ".") {
					continue
				}
				// Fast check: Stat follows symlinks to verify executable bit
				info, err := os.Stat(filepath.Join(dir, name))
				if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
					continue
				}
				found = append(found, name)
			}
			results[idx] = dirResult{
				isSys: isSystemPathDir(dir),
				tools: found,
			}
		}(i, d)
	}
	wg.Wait()

	toolSet := make(map[string]bool, 1024)
	userSeen := make(map[string]bool)
	sysSeen := make(map[string]bool)

	for _, r := range results {
		for _, t := range r.tools {
			toolSet[t] = true
			if r.isSys {
				sysSeen[t] = true
			} else {
				userSeen[t] = true
			}
		}
	}

	// Remove duplicates from sysSeen that are already in userSeen
	for t := range userSeen {
		delete(sysSeen, t)
	}

	userTools := make([]string, 0, len(userSeen))
	for t := range userSeen {
		userTools = append(userTools, t)
	}
	sort.Strings(userTools)

	sysTools := make([]string, 0, len(sysSeen))
	for t := range sysSeen {
		sysTools = append(sysTools, t)
	}
	sort.Strings(sysTools)

	// Cap prompt lists to maxTools, prioritizing user-installed tools first.
	if len(userTools) > maxTools {
		userTools = userTools[:maxTools]
		sysTools = nil
	} else if len(userTools)+len(sysTools) > maxTools {
		rem := maxTools - len(userTools)
		if rem > 0 {
			sysTools = sysTools[:rem]
		} else {
			sysTools = nil
		}
	}

	return userTools, sysTools, toolSet
}

func scanMacApps() []string {
	entries, err := os.ReadDir("/Applications")
	if err != nil {
		return nil
	}
	var apps []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".app") {
			apps = append(apps, strings.TrimSuffix(name, ".app"))
		}
	}
	sort.Strings(apps)
	if len(apps) > 80 {
		apps = apps[:80]
	}
	return apps
}

// collectShellAliases queries the user's interactive shell for defined aliases
// with a tight timeout so it never stalls `how`.
func collectShellAliases(ctx context.Context, shell string) []string {
	base := filepath.Base(shell)
	if base != "zsh" && base != "bash" {
		return nil
	}
	tctx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(tctx, shell, "-ic", "alias")
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	lines := strings.Split(string(out), "\n")
	var aliases []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" && strings.Contains(l, "=") {
			aliases = append(aliases, l)
		}
	}
	return aliases
}

// filterShadowingAliases keeps only aliases whose name shadows an installed
// executable in toolSet (e.g. `ls=eza`, `cp='cp -i'`).
func filterShadowingAliases(rawAliases []string, toolSet map[string]bool) []string {
	var shadows []string
	for _, line := range rawAliases {
		// Bash prints `alias name='val'`; zsh prints `name='val'` or `name=val`
		trimmed := strings.TrimPrefix(line, "alias ")
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(trimmed[:eq])
		if toolSet[name] {
			shadows = append(shadows, trimmed)
		}
	}
	sort.Strings(shadows)
	if len(shadows) > 40 {
		shadows = shadows[:40]
	}
	return shadows
}

// registerShellContextTools adds custom function/alias names advertised in
// HOW_SHELL_CONTEXT (formatted as "name: description" or "name=...") to toolSet
// so local verification recognizes them as available.
func registerShellContextTools(shellCtx string, toolSet map[string]bool) {
	if toolSet == nil {
		return
	}
	for _, line := range strings.Split(shellCtx, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name := line
		if idx := strings.IndexAny(name, ":= \t"); idx > 0 {
			name = name[:idx]
		}
		name = strings.TrimSpace(name)
		if name != "" {
			toolSet[name] = true
		}
	}
}
