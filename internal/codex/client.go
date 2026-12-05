package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/llm"
)

const (
	baseURL    = "https://chatgpt.com/backend-api/codex"
	identity   = "motebot/1.0"
	imageModel = "gpt-image-2"
	maxImage   = 10 << 20 // Telegram's limit for photos
)

type Client struct {
	BaseURL       string
	Model, Effort string
	Auth          interface {
		Token(ctx context.Context, force bool) (string, string, error)
	}
	http *http.Client
}

func NewClient(auth *Auth, model, effort string) *Client {
	return &Client{BaseURL: baseURL, Model: model, Effort: effort, Auth: auth, http: &http.Client{Timeout: 5 * time.Minute}}
}

func (c *Client) post(ctx context.Context, path string, body []byte, headers map[string]string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		access, account, err := c.Auth.Token(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("authorization", "Bearer "+access)
		req.Header.Set("chatgpt-account-id", account)
		req.Header.Set("content-type", "application/json")
		req.Header.Set("originator", "motebot")
		req.Header.Set("user-agent", identity)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode == http.StatusUnauthorized && attempt == 0 {
			res.Body.Close()
			continue
		}
		if res.StatusCode != http.StatusOK {
			detail, _ := io.ReadAll(io.LimitReader(res.Body, 300))
			res.Body.Close()
			return nil, fmt.Errorf("codex answered %d: %s", res.StatusCode, detail)
		}
		return res, nil
	}
}

// input converts the conversation into the Responses API form.
func input(messages []llm.Message) []any {
	var out []any
	item := func(role, kind, text string) any {
		return map[string]any{"type": "message", "role": role, "content": []map[string]string{{"type": kind, "text": text}}}
	}
	for _, m := range messages {
		switch {
		case m.Role == llm.Assistant && len(m.Native) > 0:
			for _, native := range m.Native {
				out = append(out, native)
			}
		case m.Role == llm.Assistant:
			out = append(out, item("assistant", "output_text", m.Text))
		case m.Role == llm.Tool:
			out = append(out, map[string]string{"type": "function_call_output", "call_id": m.CallID, "output": m.Text})
		default:
			content := []map[string]string{{"type": "input_text", "text": m.Text}}
			for _, f := range m.Files {
				if f.IsImage() {
					content = append(content, map[string]string{"type": "input_image", "image_url": f.DataURL()})
				} else {
					content = append(content, map[string]string{"type": "input_file", "filename": f.Name, "file_data": f.DataURL()})
				}
			}
			out = append(out, map[string]any{"type": "message", "role": "user", "content": content})
		}
	}
	return out
}

// Respond asks the model for the next step.
func (c *Client) Respond(ctx context.Context, r llm.Request) (llm.Reply, error) {
	effort := c.Effort
	if effort == "" || effort == "off" {
		effort = "low"
	}
	body := map[string]any{
		"model": c.Model, "instructions": r.Instructions, "input": input(r.Messages), "store": false, "stream": true,
		"reasoning": map[string]string{"effort": effort, "summary": "auto"}, "include": []string{"reasoning.encrypted_content"},
		"text": map[string]string{"verbosity": "medium"},
	}
	if len(r.Tools) > 0 {
		var tools []any
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.Parameters, "strict": false})
		}
		body["tools"], body["tool_choice"], body["parallel_tool_calls"] = tools, "auto", false
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return llm.Reply{}, err
	}
	res, err := c.post(ctx, "/responses", raw, map[string]string{"accept": "text/event-stream", "openai-beta": "responses=experimental"})
	if err != nil {
		return llm.Reply{}, err
	}
	defer res.Body.Close()
	return parseStream(res.Body)
}

func parseStream(r io.Reader) (llm.Reply, error) {
	out := llm.Reply{Message: llm.Message{Role: llm.Assistant}}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	completed := false
	for scanner.Scan() {
		data, found := strings.CutPrefix(scanner.Text(), "data:")
		if !found {
			continue
		}
		var event struct {
			Type     string          `json:"type"`
			Item     json.RawMessage `json:"item"`
			Message  string          `json:"message"`
			Response struct {
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &event) != nil {
			continue
		}
		switch event.Type {
		case "response.output_item.done":
			if err := add(&out, event.Item); err != nil {
				return out, err
			}
		case "response.completed", "response.done":
			completed = true
		case "response.failed", "error":
			msg := event.Message
			if event.Response.Error != nil {
				msg = event.Response.Error.Message
			}
			return out, fmt.Errorf("codex failed: %s", msg)
		}
		if completed {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return out, err
	}
	if !completed {
		return out, errors.New("codex reply ended early")
	}
	out.Message.Text = out.Text
	return out, nil
}

func add(r *llm.Reply, raw json.RawMessage) error {
	var item struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
		Content   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return err
	}
	// Item ids refer to server-side storage, which is off.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	delete(fields, "id")
	delete(fields, "status")
	clean, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	r.Message.Native = append(r.Message.Native, clean)
	switch item.Type {
	case "function_call":
		r.Calls = append(r.Calls, llm.Call{ID: item.CallID, Name: item.Name, Arguments: item.Arguments})
	case "message":
		for _, part := range item.Content {
			if part.Type == "output_text" {
				r.Text += part.Text
			}
		}
	}
	return nil
}

// Image generates one picture and returns it with a file name matching its type.
func (c *Client) Image(ctx context.Context, prompt string) ([]byte, string, error) {
	raw, err := json.Marshal(map[string]any{"prompt": prompt, "model": imageModel, "n": 1, "quality": "medium", "size": "1024x1024", "background": "opaque"})
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res, err := c.post(ctx, "/images/generations", raw, map[string]string{"x-codex-image-turn-id": random()})
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	var reply struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 24<<20)).Decode(&reply); err != nil || len(reply.Data) == 0 {
		return nil, "", errors.New("no image in the reply")
	}
	image, err := base64.StdEncoding.DecodeString(reply.Data[0].B64)
	if err != nil || len(image) > maxImage {
		return nil, "", errors.New("invalid image")
	}
	switch http.DetectContentType(image) {
	case "image/png":
		return image, "image.png", nil
	case "image/jpeg":
		return image, "image.jpg", nil
	case "image/webp":
		return image, "image.webp", nil
	}
	return nil, "", errors.New("the reply is not an image")
}
