package adapters

import (
	"path/filepath"
	"testing"
)

func TestNativeSessionStoreEnvironment(t *testing.T) {
	for _, tc := range []struct {
		adapter                interface{ Root() string }
		override, native, leaf string
	}{
		{Claude{}, "MARRO_CLAUDE_HOME", "CLAUDE_CONFIG_DIR", "projects"},
		{Codex{}, "MARRO_CODEX_HOME", "CODEX_HOME", "sessions"},
		{Pi{}, "MARRO_PI_HOME", "PI_CODING_AGENT_DIR", "sessions"},
	} {
		t.Run(tc.native, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv(tc.override, "")
			t.Setenv(tc.native, filepath.Join(root, "native"))
			if got, want := tc.adapter.Root(), filepath.Join(root, "native", tc.leaf); got != want {
				t.Fatalf("native store: got %q want %q", got, want)
			}
			t.Setenv(tc.override, filepath.Join(root, "explicit"))
			if got, want := tc.adapter.Root(), filepath.Join(root, "explicit"); got != want {
				t.Fatalf("explicit store override: got %q want %q", got, want)
			}
		})
	}
}
