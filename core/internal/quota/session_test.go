package quota

import "testing"

func TestSessionProvider(t *testing.T) {
	for _, tt := range []struct{ agent, id, want string }{
		{"codex", "OpenAI", "codex"},
		{"codex", "custom", ""},
		{"pi", "openai", ""},
		{"pi", "openai-codex", "codex"},
		{"pi", "opencode-go", "go"},
		{"opencode", "opencode", "zen"},
		{"opencode", "deepseek", "deepseek"},
		{"opencode", "openrouter", ""},
		{"claude", "anthropic", "claude"},
		{"claude", "", ""},
		{"agy", "google", "agy"},
		{"agy", "Anthropic", "agy"},
		{"agy", "openai", "agy"},
	} {
		if got := SessionProvider(tt.agent, tt.id); got != tt.want {
			t.Errorf("%s/%s: got %q, want %q", tt.agent, tt.id, got, tt.want)
		}
	}
}
