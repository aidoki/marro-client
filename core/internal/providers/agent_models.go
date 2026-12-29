package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
)

type AgentModel struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	ContextWindow int    `json:"-"`
	MaxTokens     int    `json:"-"`
	MaxInput      int    `json:"-"`
}

func ValidAgentModelID(id string) bool {
	return id != "" && len(id) <= 300 && !strings.HasPrefix(id, "-") &&
		!strings.ContainsFunc(id, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

type AgentModelCatalog struct {
	Models  []AgentModel
	Default string
}

func (p Provider) AgentModels(ctx context.Context) (AgentModelCatalog, error) {
	if p.Command == nil || p.executable == "" {
		return AgentModelCatalog{}, ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cwd, err := os.MkdirTemp("", "marro-models-")
	if err != nil {
		return AgentModelCatalog{}, fail("llm.connection", "")
	}
	defer os.RemoveAll(cwd)
	var catalog AgentModelCatalog
	switch *p.Command {
	case "pi":
		catalog, err = p.piModels(ctx, cwd)
	case "codex":
		catalog, err = p.codexModels(ctx, cwd)
	case "claude":
		catalog, err = p.claudeModels(ctx, cwd)
	case "opencode":
		catalog, err = p.openCodeModels(ctx, cwd)
	default:
		return AgentModelCatalog{}, ErrNotConfigured
	}
	if err != nil {
		return AgentModelCatalog{}, err
	}
	if p.Model != "" {
		catalog.Default = p.Model
	}
	seen := make(map[string]bool)
	models := make([]AgentModel, 0, len(catalog.Models))
	for _, model := range catalog.Models {
		if !ValidAgentModelID(model.ID) || seen[model.ID] {
			continue
		}
		seen[model.ID] = true
		models = append(models, model)
	}
	catalog.Models = models
	if !seen[catalog.Default] {
		catalog.Default = ""
	}
	return catalog, nil
}

func (p Provider) modelExchange(ctx context.Context, args []string, cwd string, env []string, requests string, consume func([]byte) (bool, error)) error {
	done := errors.New("model catalog received")
	err := agentProcess(ctx, p.executable, args, cwd, env, strings.NewReader(requests), func(line []byte) error {
		complete, err := consume(line)
		if err == nil && complete {
			return done
		}
		return err
	}, 0, false, true)
	if errors.Is(err, done) {
		return nil
	}
	if err == nil {
		return fail("llm.parse", "")
	}
	return err
}

func (p Provider) piModels(ctx context.Context, cwd string) (AgentModelCatalog, error) {
	args, env, err := p.piInvocation(ctx, cwd)
	if err != nil {
		return AgentModelCatalog{}, err
	}
	// Preserve the same isolation flags and system prompts as generation.
	args = append([]string{"--mode", "rpc"}, args[3:]...)
	type model struct {
		Provider                 string
		ID                       string
		ContextWindow, MaxTokens int
	}
	modelID := func(m model) string {
		if m.Provider == "" || m.ID == "" {
			return ""
		}
		return m.Provider + "/" + m.ID
	}
	var catalog AgentModelCatalog
	var state, models bool
	err = p.modelExchange(ctx, args, cwd, env, "{\"type\":\"get_state\"}\n{\"type\":\"get_available_models\"}\n", func(line []byte) (bool, error) {
		var row struct {
			Type    string
			Command string
			Success bool
			Data    struct {
				Model  model
				Models []model
			}
		}
		if json.Unmarshal(line, &row) != nil || row.Type != "response" || !row.Success {
			return false, fail("llm.parse", "")
		}
		switch row.Command {
		case "get_state":
			catalog.Default = modelID(row.Data.Model)
			state = true
		case "get_available_models":
			for _, m := range row.Data.Models {
				id := modelID(m)
				catalog.Models = append(catalog.Models, AgentModel{ID: id, Label: id, ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens})
			}
			models = true
		}
		return state && models, nil
	})
	return catalog, err
}

func (p Provider) claudeModels(ctx context.Context, cwd string) (AgentModelCatalog, error) {
	args, env, err := p.claudeInvocation(ctx, cwd)
	if err != nil {
		return AgentModelCatalog{}, err
	}
	args[2] = "stream-json"
	var catalog AgentModelCatalog
	err = p.modelExchange(ctx, args, cwd, env, "{\"type\":\"control_request\",\"request_id\":\"marro-models\",\"request\":{\"subtype\":\"initialize\"}}\n", func(line []byte) (bool, error) {
		var row struct {
			Type     string
			Response struct {
				RequestID string `json:"request_id"`
				Subtype   string
				Response  struct {
					Models []struct {
						Value                    string
						ContextWindow, MaxTokens int
						IsDefault                bool
					}
				}
			}
		}
		if json.Unmarshal(line, &row) != nil {
			return false, fail("llm.parse", "")
		}
		if row.Type != "control_response" || row.Response.RequestID != "marro-models" {
			return false, nil
		}
		if row.Response.Subtype != "success" || row.Response.Response.Models == nil {
			return false, fail("llm.parse", "")
		}
		for _, m := range row.Response.Response.Models {
			if m.Value != "default" {
				catalog.Models = append(catalog.Models, AgentModel{ID: m.Value, Label: m.Value, ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens})
				if m.IsDefault {
					catalog.Default = m.Value
				}
			}
		}
		return true, nil
	})
	return catalog, err
}

func (p Provider) codexModels(ctx context.Context, cwd string) (AgentModelCatalog, error) {
	args, env, err := p.codexPreflight(ctx, cwd)
	if err != nil {
		return AgentModelCatalog{}, err
	}
	var catalog AgentModelCatalog
	requests := `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"marro_model_catalog","version":"1"}}}
{"method":"initialized","params":{}}
{"id":2,"method":"model/list","params":{"limit":100}}
`
	err = p.modelExchange(ctx, append(args, "app-server", "--strict-config", "--listen", "stdio://"), cwd, env, requests, func(line []byte) (bool, error) {
		var row struct {
			ID     int
			Result struct {
				Data []struct {
					Model         string
					ContextWindow int
					IsDefault     bool `json:"isDefault"`
					Hidden        bool
				}
				NextCursor *string `json:"nextCursor"`
			}
		}
		if json.Unmarshal(line, &row) != nil {
			return false, fail("llm.parse", "")
		}
		if row.ID != 2 {
			return false, nil
		}
		if row.Result.Data == nil || row.Result.NextCursor != nil {
			return false, fail("llm.parse", "")
		}
		for _, m := range row.Result.Data {
			if !m.Hidden {
				catalog.Models = append(catalog.Models, AgentModel{ID: m.Model, Label: m.Model, ContextWindow: m.ContextWindow})
				if m.IsDefault {
					catalog.Default = m.Model
				}
			}
		}
		return true, nil
	})
	return catalog, err
}

func (p Provider) openCodeModels(ctx context.Context, cwd string) (AgentModelCatalog, error) {
	run, err := p.prepareOpenCode(ctx, cwd)
	if err != nil {
		return AgentModelCatalog{}, err
	}
	if err := run.checkProtocol(ctx); err != nil {
		return AgentModelCatalog{}, err
	}
	args := []string{"--pure", "--log-level", "ERROR", "models"}
	config := []string{"--pure", "--log-level", "ERROR", "debug", "config"}
	if run.v2 {
		args = []string{"models", "--standalone", "--log-level", "error"}
		config = []string{"--log-level", "error", "debug", "config"}
	}
	out, err := run.capture(ctx, args, 0, 1<<20)
	if err != nil {
		return AgentModelCatalog{}, err
	}
	var catalog AgentModelCatalog
	var limits AgentModel
	if raw, err := run.capture(ctx, config, 0, openCodeConfigLimit); err == nil {
		var settings struct {
			Model    string
			Provider map[string]struct {
				Models map[string]struct {
					Limit struct{ Context, Input, Output int }
				}
			}
		}
		if json.Unmarshal(raw, &settings) == nil {
			catalog.Default = settings.Model
			provider, model, _ := strings.Cut(settings.Model, "/")
			limit := settings.Provider[provider].Models[model].Limit
			limits = AgentModel{ID: settings.Model, Label: settings.Model, ContextWindow: limit.Context, MaxTokens: limit.Output, MaxInput: limit.Input}
		}
	}
	for _, line := range strings.Split(string(out), "\n") {
		id := strings.TrimSpace(line)
		provider, model, found := strings.Cut(id, "/")
		if found && provider != "" && model != "" && !slices.Contains([]string{"http:", "https:"}, provider) {
			if id == limits.ID {
				catalog.Models = append(catalog.Models, limits)
			} else {
				catalog.Models = append(catalog.Models, AgentModel{ID: id, Label: id})
			}
		}
	}
	return catalog, nil
}
