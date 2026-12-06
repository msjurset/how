package sysctx

import (
	"reflect"
	"testing"
)

func TestExtractCommandBinaries(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		want []string
	}{
		{
			name: "simple pipeline",
			cmd:  `ls -lt | head -n 10`,
			want: []string{"ls", "head"},
		},
		{
			name: "env assignment and logical chain",
			cmd:  `LC_ALL=C find . -maxdepth 1 -type d -print0 | xargs -0 stat -f "%m %N" | sort -rn | head -n 10`,
			want: []string{"find", "xargs", "stat", "sort", "head"},
		},
		{
			name: "quoted pipes ignored",
			cmd:  `rg "foo|bar" . && wc -l`,
			want: []string{"rg", "wc"},
		},
		{
			name: "sudo wrapper",
			cmd:  `sudo -u root lsof -i :8080`,
			want: []string{"sudo", "lsof"},
		},
		{
			name: "for loop",
			cmd:  `for f in *.txt; do grep "hello" "$f"; done`,
			want: []string{"grep"},
		},
		{
			name: "heredoc YAML ignored",
			cmd: "cat <<'EOF' > ~/Desktop/.sortie.yaml\nrules:\n  - name: pngs\n    action:\n      type: move\nEOF\nsortie watch ~/Desktop",
			want: []string{"cat", "sortie"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCommandBinaries(tc.cmd)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ExtractCommandBinaries(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

func TestIsSecretEnvName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"GEMINI_API_KEY", true},
		{"GITHUB_TOKEN", true},
		{"AWS_SECRET_ACCESS_KEY", true},
		{"DB_PASSWORD", true},
		{"EDITOR", false},
		{"HOMEBREW_PREFIX", false},
		{"GOPATH", false},
	}
	for _, tc := range tests {
		if got := isSecretEnvName(tc.name); got != tc.want {
			t.Errorf("isSecretEnvName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFindMissingTools(t *testing.T) {
	snap := Snapshot{
		ToolSet: map[string]bool{
			"find": true,
			"sort": true,
			"head": true,
		},
	}
	missing := snap.FindMissingTools("find . -type d | definitely_not_installed_xyz123 | head -n 10", []string{"find", "definitely_not_installed_xyz123"})
	want := []string{"definitely_not_installed_xyz123"}
	if !reflect.DeepEqual(missing, want) {
		t.Errorf("FindMissingTools = %v, want %v", missing, want)
	}
}

func TestFilterShadowingAliases(t *testing.T) {
	toolSet := map[string]bool{
		"ls":   true,
		"grep": true,
		"cp":   true,
	}
	raw := []string{
		"ls=eza",
		"alias grep='grep --color'",
		"ll='ls -la'",
		"gs='git status'",
	}
	got := filterShadowingAliases(raw, toolSet)
	want := []string{"grep='grep --color'", "ls=eza"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filterShadowingAliases = %v, want %v", got, want)
	}
}
