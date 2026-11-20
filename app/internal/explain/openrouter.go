package explain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultModels are free OpenRouter models, in order of preference, used
// unless AI_MODEL names others (comma-separated). Free models are rate
// limited and sometimes unavailable, so OpenRouter falls back down the list
// within one request. Chosen by testing the demo's refusal on each: the
// first answered correctly in about 5 s and passed the number check.
const DefaultModels = "nvidia/nemotron-3-ultra-550b-a55b:free,nvidia/nemotron-3.5-super-vl:free,google/gemma-4-31b-it:free"

const openRouterURL = "https://openrouter.ai/api/v1/chat/completions"

// OpenRouter writes replies through OpenRouter's chat completions API.
type OpenRouter struct {
	key, url string
	models   []string
	http     *http.Client
}

// NewOpenRouter builds a writer with an API key and a comma-separated list
// of models, first preferred.
func NewOpenRouter(apiKey, models string) *OpenRouter {
	if strings.TrimSpace(models) == "" {
		models = DefaultModels
	}
	o := &OpenRouter{key: apiKey, url: openRouterURL, http: &http.Client{Timeout: 60 * time.Second}}
	for _, m := range strings.Split(models, ",") {
		if m = strings.TrimSpace(m); m != "" {
			o.models = append(o.models, m)
		}
	}
	return o
}

// Model is the preferred model's ID (answers say which one wrote them).
func (o *OpenRouter) Model() string { return o.models[0] }

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model     string        `json:"model"`
	Models    []string      `json:"models,omitempty"` // fallbacks, tried in order
	Messages  []chatMessage `json:"messages"`
	MaxTokens int           `json:"max_tokens"`
}

type chatResponse struct {
	Model   string `json:"model"` // the model that answered
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// Write sends one request. Nothing identifying the project or its users is
// sent: no referer or title headers, only the prompt.
func (o *OpenRouter) Write(ctx context.Context, system, user string) (string, string, error) {
	cr := chatRequest{
		Model:     o.models[0],
		Messages:  []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: user}},
		MaxTokens: 4000,
	}
	if len(o.models) > 1 {
		cr.Models = o.models
	}
	body, _ := json.Marshal(cr)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+o.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		return "", "", errors.New("could not reach OpenRouter")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out chatResponse
	_ = json.Unmarshal(raw, &out)
	if out.Error != nil {
		return "", "", fmt.Errorf("OpenRouter returned %d: %s", resp.StatusCode, out.Error.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("OpenRouter returned %d", resp.StatusCode)
	}
	if len(out.Choices) == 0 {
		return "", "", errors.New("OpenRouter returned no reply")
	}
	c := out.Choices[0]
	switch c.FinishReason {
	case "content_filter":
		return "", "", errors.New("the model declined to write this explanation")
	case "length":
		return "", "", errors.New("the reply was cut off")
	}
	used := out.Model
	if used == "" {
		used = o.models[0]
	}
	return strings.TrimSpace(c.Message.Content), used, nil
}
