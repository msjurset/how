package credentials

import "testing"

func TestOpRefHelpers(t *testing.T) {
	tests := []struct {
		in     string
		wantOp bool
		clean  string
	}{
		{`"op://Private/Gemini API Key/credential"`, true, "op://Private/Gemini API Key/credential"},
		{"  op://Work/Key/password  ", true, "op://Work/Key/password"},
		{"AIzaSyTestKey123", false, "AIzaSyTestKey123"},
		{"", false, ""},
	}
	for _, tc := range tests {
		if got := IsOpRef(tc.in); got != tc.wantOp {
			t.Errorf("IsOpRef(%q) = %v, want %v", tc.in, got, tc.wantOp)
		}
		if got := CleanOpRef(tc.in); got != tc.clean {
			t.Errorf("CleanOpRef(%q) = %q, want %q", tc.in, got, tc.clean)
		}
	}
}
