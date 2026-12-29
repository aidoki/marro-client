package briefing

import (
	"context"
	"encoding/json"

	"marro/core/internal/providers"
)

const unknownPromptBytes = 32 << 10

type promptBudget struct {
	bytes, tokens int
	known         bool
}

func fallbackBudget() promptBudget { return promptBudget{bytes: unknownPromptBytes} }

// Query only the isolated CLI's model catalog. Never infer a window from a
// similarly named model: the same model can have different provider limits.
func modelBudget(ctx context.Context, p *providers.Provider) promptBudget {
	if p != nil {
		catalog, err := p.AgentModels(ctx)
		if err == nil && catalog.Default != "" {
			for _, m := range catalog.Models {
				if m.ID == catalog.Default && m.ContextWindow > 0 {
					return contextBudget(m)
				}
			}
		}
	}
	return fallbackBudget()
}

func contextBudget(m providers.AgentModel) promptBudget {
	// Allow for output, hidden CLI instructions and tokenizer variation. A
	// model's maximum output is a ceiling, not the length of a typical report.
	output := min(8192, max(512, m.ContextWindow/10))
	if m.MaxTokens > 0 {
		output = min(output, m.MaxTokens)
	}
	input := m.ContextWindow - output
	if m.MaxInput > 0 {
		input = min(input, m.MaxInput)
	}
	return promptBudget{known: true, tokens: input - max(512, input/20), bytes: providers.AgentPromptLimit - 512}
}

// Agent CLIs receive the prompt inside a second JSON string. Account for
// escapes and estimate tokens on that representation, including punctuation.
// Charge only complete items, so a large skipped item cannot exhaust the rest.
func (b *promptBudget) take(piece string) bool {
	size, tokens := len(piece), 0
	if b.known {
		wire, _ := json.Marshal(piece)
		size = len(wire) - 2
		units := 0
		for _, r := range string(wire[1 : len(wire)-1]) {
			switch {
			case r > 0xffff:
				units += 18
			case r >= 128:
				units += 6
			case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
				units += 2
			default:
				units += 3
			}
		}
		tokens = (units + 5) / 6
	}
	if size > b.bytes || tokens > b.tokens {
		return false
	}
	b.bytes -= size
	b.tokens -= tokens
	return true
}
