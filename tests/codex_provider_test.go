package tests

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ahmadarif-lab/motebot/internal/codex"
	"github.com/ahmadarif-lab/motebot/internal/llm"
)

type fixedToken struct{}

func (fixedToken) Token(context.Context, bool) (string, string, error) {
	return "token", "account", nil
}

func TestCodexStream(t *testing.T) {
	var sent []string
	replies := []string{`event: x
data: {"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_1","encrypted_content":"abc","summary":[]}}

data: {"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","status":"completed","call_id":"call_1","name":"web_search","arguments":"{\"query\":\"x\"}"}}

data: {"type":"response.output_item.done","item":{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"hello"}]}}

data: {"type":"response.completed","response":{}}
`, `data: {"type":"response.failed","response":{"error":{"message":"quota"}}}` + "\n", "data: {}\n"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sent = append(sent, string(raw))
		io.WriteString(w, replies[len(sent)-1])
	}))
	defer server.Close()
	c := codex.NewClient(nil, "m", "low")
	c.BaseURL, c.Auth = server.URL, fixedToken{}

	request := llm.Request{Messages: []llm.Message{{Role: llm.User, Text: "hi"}}}
	reply, err := c.Respond(context.Background(), request)
	if err != nil || reply.Text != "hello" || len(reply.Calls) != 1 || reply.Calls[0].ID != "call_1" || len(reply.Message.Native) != 3 {
		t.Fatalf("%+v %v", reply, err)
	}
	for _, item := range reply.Message.Native {
		if strings.Contains(string(item), `"id"`) {
			t.Fatalf("server id kept: %s", item)
		}
	}
	// The earlier turn goes back as it came, followed by the tool result.
	request.Messages = append(request.Messages, reply.Message, llm.Message{Role: llm.Tool, CallID: "call_1", Text: "result"})
	if _, err := c.Respond(context.Background(), request); err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("failure: %v", err)
	}
	for _, want := range []string{`"encrypted_content":"abc"`, `"function_call_output"`, `"call_id":"call_1"`} {
		if !strings.Contains(sent[1], want) {
			t.Errorf("missing %s in %s", want, sent[1])
		}
	}
	if _, err := c.Respond(context.Background(), request); err == nil {
		t.Fatal("a cut-off reply was accepted")
	}
}

func TestCodexSendsFiles(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		io.WriteString(w, `data: {"type":"response.completed","response":{}}`+"\n")
	}))
	defer server.Close()
	c := codex.NewClient(nil, "m", "low")
	c.BaseURL, c.Auth = server.URL, fixedToken{}
	if _, err := c.Respond(context.Background(), withFiles()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"input_image"`, `"image_url":"data:image/png;base64,eA=="`, `"input_file"`, `"filename":"a.pdf"`, `"file_data":"data:application/pdf;base64,eQ=="`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}
