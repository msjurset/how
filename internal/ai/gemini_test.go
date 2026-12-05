package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/msjurset/how/internal/sysctx"
)

func TestAskLocalRetriesOnMissingTool(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var payload LocalResponse
		if calls == 1 {
			payload = LocalResponse{
				Mode:        "action",
				Achievable:  true,
				Explanation: "Uses a missing tool.",
				Command:     "nonexistent_magic_tool_999 --list",
				ToolsUsed:   []string{"nonexistent_magic_tool_999"},
			}
		} else {
			payload = LocalResponse{
				Mode:        "action",
				Achievable:  true,
				Explanation: "Uses ls and head.",
				Command:     "ls -dt */ | head -n 10",
				ToolsUsed:   []string{"ls", "head"},
			}
		}
		b, _ := json.Marshal(payload)
		resp := map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]any{{"text": string(b)}}}},
			},
			"usageMetadata": map[string]any{
				"promptTokenCount":     120,
				"candidatesTokenCount": 45,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	client := NewClient("test-key", "gemini-4-hydrogen", nil, "gemini-4-hydrogen", 1024, 5*time.Second)
	client.BaseURL = srv.URL

	snap := sysctx.Snapshot{
		OS:    "darwin",
		Arch:  "arm64",
		Shell: "/bin/zsh",
		CWD:   "/tmp",
		ToolSet: map[string]bool{
			"ls":   true,
			"head": true,
		},
	}

	got, err := client.AskLocal(context.Background(), "list top 10 dirs", snap, "", "")
	if err != nil {
		t.Fatalf("AskLocal failed: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 API calls (initial + retry), got %d", calls)
	}
	if !got.Achievable || got.Command != "ls -dt */ | head -n 10" {
		t.Errorf("unexpected response: %+v", got)
	}
}
