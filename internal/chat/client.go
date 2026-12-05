// Package chat talks to providers that offer the Chat Completions API with an
// API key: DeepSeek, Z.ai and other compatible services.
package chat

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

	"github.com/ahmadarif-lab/motebot/internal/llm"
)

// Flavor selects the provider-specific request fields.
type Flavor string

const (
	DeepSeek Flavor = "deepseek"
	Zai      Flavor = "zai"
	Generic  Flavor = "openai"
)

type Client struct {
	BaseURL, Key, Model, Effort string
	Flavor                      Flavor
	http                        *http.Client
}

func New(flavor Flavor, baseURL, key, model, effort string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Key: key, Model: model, Effort: effort, Flavor: flavor, http: &http.Client{Timeout: 5 * time.Minute}}
}

// effort maps the configured level to what the provider accepts.
func (c *Client) effort(body map[string]any) {
	level := map[string]string{"low": "low", "medium": "high", "high": "high", "max": "max"}[c.Effort]
	switch c.Flavor {
	case DeepSeek:
		if c.Effort == "off" {
			body["thinking"] = map[string]string{"type": "disabled"}
		} else if level != "" {
			body["reasoning_effort"] = level
		}
	case Zai:
		if level != "" {
			body["thinking"] = map[string]string{"type": "enabled"}
			body["reasoning_effort"] = level
		}
	}
}

// content is the plain text, or a list of parts when files come with it. Whether
// a file can be read depends on the provider and model; others refuse the request.
func content(m llm.Message) any {
	if len(m.Files) == 0 {
		return m.Text
	}
	parts := []map[string]any{{"type": "text", "text": m.Text}}
	for _, f := range m.Files {
		if f.IsImage() {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": f.DataURL()}})
		} else {
			parts = append(parts, map[string]any{"type": "file", "file": map[string]string{"filename": f.Name, "file_data": f.DataURL()}})
		}
	}
	return parts
}

func (c *Client) Respond(ctx context.Context, r llm.Request) (llm.Reply, error) {
	var out llm.Reply
	messages := []any{map[string]string{"role": "system", "content": r.Instructions}}
	for _, m := range r.Messages {
		switch {
		case m.Role == llm.Assistant && len(m.Native) == 1:
			messages = append(messages, m.Native[0])
		case m.Role == llm.Tool:
			messages = append(messages, map[string]string{"role": "tool", "tool_call_id": m.CallID, "content": m.Text})
		default:
			messages = append(messages, map[string]any{"role": string(m.Role), "content": content(m)})
		}
	}
	body := map[string]any{"model": c.Model, "messages": messages, "stream": false}
	if len(r.Tools) > 0 {
		var tools []any
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}})
		}
		body["tools"], body["tool_choice"] = tools, "auto"
	}
	c.effort(body)
	raw, err := json.Marshal(body)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("authorization", "Bearer "+c.Key)
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", "motebot/1.0")
	res, err := c.http.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return out, fmt.Errorf("provider answered %d: %s", res.StatusCode, strings.ReplaceAll(string(detail), c.Key, "<key>"))
	}
	var reply struct {
		Choices []struct {
			Message json.RawMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&reply); err != nil || len(reply.Choices) == 0 {
		return out, errors.New("provider sent no answer")
	}
	var message struct {
		Content   string `json:"content"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(reply.Choices[0].Message, &message); err != nil {
		return out, err
	}
	out.Text = message.Content
	for _, call := range message.ToolCalls {
		out.Calls = append(out.Calls, llm.Call{ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments})
	}
	out.Message = llm.Message{Role: llm.Assistant, Text: message.Content, Native: []json.RawMessage{reply.Choices[0].Message}}
	return out, nil
}
