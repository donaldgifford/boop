/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package classify

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// openAI is the OpenAI-compatible chat completions API, which most
// self-hosted model servers and hosted gateways speak (DESIGN-0011 §
// Providers). The answer is constrained with a strict json_schema
// response format where the server supports one; Parse checks it either
// way.
type openAI struct{ prompted }

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIRequest struct {
	Model          string          `json:"model"`
	Messages       []openAIMessage `json:"messages"`
	MaxTokens      int             `json:"max_tokens"`
	Temperature    float64         `json:"temperature"`
	ResponseFormat map[string]any  `json:"response_format"`
}

func (openAI) request(ctx context.Context, ep *Endpoint, p *Prompt) (*http.Request, error) {
	req, err := postJSON(ctx, strings.TrimSuffix(ep.URL, "/")+"/chat/completions", &openAIRequest{
		Model:          ep.Model,
		Messages:       []openAIMessage{{Role: "system", Content: p.System}, {Role: "user", Content: p.User}},
		MaxTokens:      maxTokens,
		Temperature:    0,
		ResponseFormat: schemaFormat(jsonSchema, map[string]any{"name": "classification", "strict": true, "schema": schema}),
	})
	if err != nil {
		return nil, err
	}
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	return req, nil
}

type openAIResponse struct {
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (openAI) answer(_ *Prompt, body []byte) (string, int, int, error) {
	var r openAIResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return "", 0, 0, offSchema("response is not chat completions JSON")
	}
	in, out := r.Usage.PromptTokens, r.Usage.CompletionTokens
	if len(r.Choices) != 1 {
		return "", in, out, offSchema("response has %d choices", len(r.Choices))
	}
	c := &r.Choices[0]
	switch {
	case c.Message.Refusal != nil && *c.Message.Refusal != "":
		return "", in, out, offSchema("the model refused")
	case c.FinishReason != "stop":
		return "", in, out, offSchema("finish_reason %q", clip(c.FinishReason))
	case c.Message.Content == nil:
		return "", in, out, offSchema("no content")
	}
	return *c.Message.Content, in, out, nil
}

// anthropic is the Anthropic Messages API (DESIGN-0011 § Providers),
// requested with a JSON schema output format and low effort; any
// thinking blocks are ignored and only text is read.
type anthropic struct{ prompted }

// jsonSchema is both providers' name for a JSON schema output format.
const jsonSchema = "json_schema"

// schemaFormat is a JSON schema output format: its type, and under key
// the schema or its wrapper.
func schemaFormat(key string, v any) map[string]any {
	return map[string]any{"type": jsonSchema, key: v}
}

// AnthropicVersion is the API version sent as anthropic-version.
const AnthropicVersion = "2026-10-21"

// DefaultAnthropicURL is the Anthropic API's base URL.
const DefaultAnthropicURL = "https://api.anthropic.com"

type anthropicRequest struct {
	Model        string          `json:"model"`
	MaxTokens    int             `json:"max_tokens"`
	System       string          `json:"system"`
	Messages     []openAIMessage `json:"messages"`
	OutputConfig map[string]any  `json:"output_config"`
}

func (anthropic) request(ctx context.Context, ep *Endpoint, p *Prompt) (*http.Request, error) {
	req, err := postJSON(ctx, strings.TrimSuffix(ep.URL, "/")+"/v1/messages", &anthropicRequest{
		Model:     ep.Model,
		MaxTokens: maxTokens,
		System:    p.System,
		Messages:  []openAIMessage{{Role: "user", Content: p.User}},
		OutputConfig: map[string]any{
			"effort": "low",
			"format": schemaFormat("schema", schema),
		},
	})
	if err != nil {
		return nil, err
	}
	req.Header.Set("anthropic-version", AnthropicVersion)
	if ep.APIKey != "" {
		req.Header.Set("x-api-key", ep.APIKey)
	}
	return req, nil
}

type anthropicResponse struct {
	Type    string `json:"type"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (anthropic) answer(_ *Prompt, body []byte) (string, int, int, error) {
	var r anthropicResponse
	if err := json.Unmarshal(body, &r); err != nil || r.Type != "message" {
		return "", 0, 0, offSchema("response is not a Messages API message")
	}
	in, out := r.Usage.InputTokens, r.Usage.OutputTokens
	if r.StopReason != "end_turn" {
		// max_tokens cut it short; refusal declined it.
		return "", in, out, offSchema("stop_reason %q", clip(r.StopReason))
	}
	var b strings.Builder
	for _, c := range r.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return b.String(), in, out, nil
}
