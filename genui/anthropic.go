package genui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	DefaultAnthropicModel    = "claude-sonnet-5"
	DefaultAnthropicEndpoint = "https://api.anthropic.com/v1/messages"
	anthropicVersion         = "2023-06-01"
	composeToolName          = "emit_composition"
)

type AnthropicComposer struct{ cfg AnthropicConfig }

type AnthropicConfig struct {
	APIKey     string
	Model      string
	Endpoint   string
	MaxTokens  int
	HTTPClient *http.Client
	Retries    int
}

func NewAnthropicComposer(cfg AnthropicConfig) *AnthropicComposer {
	if cfg.Model == "" {
		cfg.Model = DefaultAnthropicModel
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = DefaultAnthropicEndpoint
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 2048
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if cfg.Retries < 0 {
		cfg.Retries = 0
	} else if cfg.Retries == 0 {
		cfg.Retries = 1
	}
	return &AnthropicComposer{cfg: cfg}
}

func (a *AnthropicComposer) key() string {
	if a.cfg.APIKey != "" {
		return a.cfg.APIKey
	}
	return os.Getenv("ANTHROPIC_API_KEY")
}

func (a *AnthropicComposer) Compose(ctx context.Context, prompt string, r Registry) (Composition, error) {
	if a.key() == "" {
		return Composition{}, fmt.Errorf("genui: no Anthropic API key (set APIKey or ANTHROPIC_API_KEY)")
	}
	msgs := []anthropicMessage{{Role: "user", Content: []anthropicBlock{{Type: "text", Text: prompt}}}}
	actions, _ := ctx.Value(actionsContextKey{}).([]string)

	var lastErr error
	for attempt := 0; attempt <= a.cfg.Retries; attempt++ {
		raw, err := a.call(ctx, r, msgs)
		if err != nil {
			return Composition{}, err
		}
		var c Composition
		if err := json.Unmarshal(raw, &c); err != nil {
			lastErr = fmt.Errorf("genui: model returned a tool input that is not a composition: %w", err)
		} else if verr := Validate(c, r, actions); verr != nil {
			lastErr = verr
		} else {
			return c, nil
		}
		if attempt == a.cfg.Retries {
			break
		}
		msgs = append(msgs,
			anthropicMessage{Role: "assistant", Content: []anthropicBlock{{Type: "text", Text: string(raw)}}},
			anthropicMessage{Role: "user", Content: []anthropicBlock{{Type: "text",
				Text: "That composition was refused: " + lastErr.Error() +
					"\n\nEmit a corrected composition. Use only the components and props in the tool schema."}}},
		)
	}
	return Composition{}, fmt.Errorf("genui: model produced no valid composition in %d attempts: %w", a.cfg.Retries+1, lastErr)
}

type actionsContextKey struct{}

func WithActionsContext(ctx context.Context, actions []string) context.Context {
	return context.WithValue(ctx, actionsContextKey{}, slices.Clone(actions))
}

type anthropicBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

func (a *AnthropicComposer) call(ctx context.Context, r Registry, msgs []anthropicMessage) (json.RawMessage, error) {
	enc, err := json.Marshal(map[string]any{
		"model":       a.cfg.Model,
		"max_tokens":  a.cfg.MaxTokens,
		"system":      systemPrompt(r),
		"messages":    msgs,
		"tools":       []any{map[string]any{"name": composeToolName, "description": "Emit the composition to render. This is the only way to answer.", "input_schema": compositionJSONSchema(r)}},
		"tool_choice": map[string]any{"type": "tool", "name": composeToolName},
	})
	if err != nil {
		return nil, fmt.Errorf("genui: encoding request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.Endpoint, bytes.NewReader(enc))
	if err != nil {
		return nil, fmt.Errorf("genui: building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", a.key())
	req.Header.Set("anthropic-version", anthropicVersion)

	resp, err := a.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("genui: calling the model: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Type string `json:"type"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return nil, fmt.Errorf("genui: model returned %d (%s)", resp.StatusCode, e.Error.Type)
	}
	var out struct {
		Content []anthropicBlock `json:"content"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("genui: decoding response: %w", err)
	}
	for _, b := range out.Content {
		if b.Type == "tool_use" && b.Name == composeToolName && len(b.Input) > 0 {
			return b.Input, nil
		}
	}
	return nil, fmt.Errorf("genui: model answered without calling %s", composeToolName)
}

func systemPrompt(r Registry) string {
	var b strings.Builder
	b.WriteString("You compose user interfaces by choosing components from a fixed registry.\n\n" +
		"You cannot write HTML, CSS, JavaScript, or free-form styling. " +
		"You name components and set their declared props; anything else is refused.\n\nAvailable components:\n")
	for _, name := range r.Names() {
		spec, _ := r.Lookup(name)
		b.WriteString("- " + name)
		if len(spec.Props) > 0 {
			parts := make([]string, 0, len(spec.Props))
			for _, p := range spec.Props {
				s := p.Name + ": " + string(p.Type)
				if len(p.Enum) > 0 {
					s += " one of " + strings.Join(p.Enum, "|")
				}
				if p.Required {
					s += ", required"
				}
				parts = append(parts, s)
			}
			b.WriteString(" (props: " + strings.Join(parts, "; ") + ")")
		}
		if spec.AcceptsChildren {
			b.WriteString(" [accepts children]")
		}
		if spec.CarriesAction {
			b.WriteString(" [may carry an action]")
		}
		b.WriteString("\n")
	}
	b.WriteString("\nCompose something useful and readable for the request. Prefer a Stack or Card at the root. Keep it under 40 nodes.")
	return b.String()
}

func compositionJSONSchema(r Registry) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"schemaVersion": map[string]any{"type": "string", "enum": []string{SchemaVersion}},
			"root": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"component": map[string]any{"type": "string", "enum": r.Names()},
					"props":     map[string]any{"type": "object"},
					"action":    map[string]any{"type": "string"},
					"children":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				},
				"required": []string{"component"},
			},
		},
		"required": []string{"schemaVersion", "root"},
	}
}
