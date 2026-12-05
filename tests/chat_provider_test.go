package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ahmadarif-lab/motebot/internal/chat"
	"github.com/ahmadarif-lab/motebot/internal/llm"
)

func TestToolRoundTripKeepsReasoning(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if r.Header.Get("authorization") != "Bearer k" || r.URL.Path != "/chat/completions" {
			http.Error(w, "bad", 400)
			return
		}
		if len(bodies) == 1 {
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"think","tool_calls":[{"id":"c1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"x\"}"}}]}}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer server.Close()
	c := chat.New(chat.DeepSeek, server.URL+"/", "k", "m", "medium")
	request := llm.Request{Instructions: "sys", Messages: []llm.Message{{Role: llm.User, Text: "hi"}},
		Tools: []llm.Function{{Name: "web_search", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	first, err := c.Respond(context.Background(), request)
	if err != nil || len(first.Calls) != 1 || first.Calls[0].ID != "c1" {
		t.Fatalf("%+v %v", first, err)
	}
	request.Messages = append(request.Messages, first.Message, llm.Message{Role: llm.Tool, CallID: "c1", Text: "result"})
	if second, err := c.Respond(context.Background(), request); err != nil || second.Text != "done" {
		t.Fatalf("%+v %v", second, err)
	}
	for _, want := range []string{`"reasoning_content":"think"`, `"tool_call_id":"c1"`, `"reasoning_effort":"high"`, `"role":"system"`} {
		if !strings.Contains(bodies[1], want) {
			t.Errorf("missing %s in %s", want, bodies[1])
		}
	}
}

func withFiles() llm.Request {
	return llm.Request{Messages: []llm.Message{{Role: llm.User, Text: "see", Files: []llm.File{
		{Name: "a.png", Type: "image/png", Data: []byte("x")}, {Name: "a.pdf", Type: "application/pdf", Data: []byte("y")}}}}}
}

func TestChatSendsFiles(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	if _, err := chat.New(chat.Generic, server.URL, "k", "m", "").Respond(context.Background(), withFiles()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"type":"text"`, `"image_url":{"url":"data:image/png;base64,eA=="}`, `"filename":"a.pdf"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}
