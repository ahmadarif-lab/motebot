// Package tests exercises the program from outside, through its public API.
package tests

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/bot"
	"github.com/ahmadarif-lab/motebot/internal/config"
	"github.com/ahmadarif-lab/motebot/internal/llm"
	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

// TestMain also serves as a tiny MCP server when started by the bot under test.
func TestMain(m *testing.M) {
	if os.Getenv("MCP_HELPER") != "1" {
		os.Exit(m.Run())
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var r struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &r) != nil || r.ID == nil {
			continue
		}
		var result any = map[string]any{"protocolVersion": "2025-06-18"}
		switch r.Method {
		case "tools/list":
			var tools []map[string]any
			for _, n := range []string{"read", "write", "forbidden", "env"} {
				tools = append(tools, map[string]any{"name": n, "description": n, "inputSchema": map[string]any{"type": "object"}})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			var p struct{ Name string }
			json.Unmarshal(r.Params, &p)
			text := "ran " + p.Name
			if p.Name == "env" {
				text = strings.Join(os.Environ(), "\n")
			}
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": r.ID, "result": result})
		os.Stdout.Write(append(out, '\n'))
	}
	os.Exit(0)
}

type sent struct {
	method string
	body   map[string]any
	raw    string
}

type fakeTelegram struct {
	mu    sync.Mutex
	calls []sent
	click chan string       // callback data of approval buttons
	files map[string]string // content of the files that can be downloaded, by id
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if id, found := strings.CutPrefix(r.URL.Path, "/file/bot123:token/"); found {
		io.WriteString(w, f.files[id])
		return
	}
	raw, _ := io.ReadAll(r.Body)
	s := sent{method: r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], raw: string(raw)}
	json.Unmarshal(raw, &s.body)
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
	if m, ok := s.body["reply_markup"].(map[string]any); ok {
		f.click <- m["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)["callback_data"].(string)
	}
	if s.method == "getFile" {
		id, _ := s.body["file_id"].(string)
		out, _ := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"file_path": id, "file_size": len(f.files[id])}})
		w.Write(out)
		return
	}
	if s.method == "getMe" {
		io.WriteString(w, `{"ok":true,"result":{"id":1000,"is_bot":true,"username":"Test_bot"}}`)
		return
	}
	io.WriteString(w, `{"ok":true,"result":{"message_id":7,"chat":{"id":1,"type":"private"}}}`)
}

func (f *fakeTelegram) all(method string) []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sent
	for _, s := range f.calls {
		if s.method == method {
			out = append(out, s)
		}
	}
	return out
}

func (f *fakeTelegram) texts() string {
	var out []string
	for _, s := range f.all("sendMessage") {
		out = append(out, s.body["text"].(string))
	}
	return strings.Join(out, "\n---\n")
}

type fakeModel struct {
	mu       sync.Mutex
	script   []llm.Reply
	requests []llm.Request
}

func (m *fakeModel) Respond(_ context.Context, r llm.Request) (llm.Reply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.Messages = slices.Clone(r.Messages)
	m.requests = append(m.requests, r)
	if len(m.script) == 0 {
		return llm.Reply{Text: "done", Message: llm.Message{Role: llm.Assistant, Text: "done"}}, nil
	}
	next := m.script[0]
	m.script = m.script[1:]
	return next, nil
}

func (m *fakeModel) Image(context.Context, string) ([]byte, string, error) {
	return []byte("\x89PNG-bytes"), "image.png", nil
}

func (m *fakeModel) offered(i int) []string {
	var out []string
	for _, t := range m.requests[i].Tools {
		out = append(out, t.Name)
	}
	return out
}

// outputs returns the tool results the model was given.
func (m *fakeModel) outputs() string {
	var out []string
	for _, x := range m.requests[len(m.requests)-1].Messages {
		if x.Role == llm.Tool {
			out = append(out, x.Text)
		}
	}
	return strings.Join(out, "\n")
}

type noSearch struct{}

func (noSearch) Search(context.Context, string) (string, error) { return "results", nil }

func call(name, args string) llm.Reply {
	return llm.Reply{Calls: []llm.Call{{ID: "c-" + name, Name: name, Arguments: args}}, Message: llm.Message{Role: llm.Assistant}}
}

const owner = 42

// helperCommand is this test binary, which acts as an MCP server when asked to.
func helperCommand(t *testing.T) string { return os.Args[0] }

type harness struct {
	*bot.Bot
	cfg *config.Config
}

func setup(t *testing.T, public bool, script ...llm.Reply) (harness, *fakeTelegram, *fakeModel) {
	t.Helper()
	dir := t.TempDir()
	secret := filepath.Join(dir, "private.md")
	os.WriteFile(secret, []byte("PRIVATE-NOTES"), 0o600)
	cfg := &config.Config{Name: "t", StateDir: dir, Provider: "codex", Public: public, Search: true, Images: true, NodeDir: "/usr/bin", MCPIdleMinutes: 5,
		Limits: config.Limits{MessagesPerUserHour: 100, MessagesPerHour: 100, ImagesPerUserHour: 1, ImagesPerHour: 5, ToolRounds: 8}}
	if !public {
		t.Setenv("MCP_HELPER", "1")
		t.Setenv("ALLOWED_SECRET", "for-the-server")
		t.Setenv("TELEGRAM_BOT_TOKEN", "123:bot-secret")
		cfg.AllowedUsers, cfg.PrivatePromptFiles, cfg.MCPChatCommands = []int64{owner}, []string{secret}, true
		cfg.MCP = map[string]config.Server{"demo": {Description: "demo", Command: os.Args[0], PassEnv: []string{"MCP_HELPER", "ALLOWED_SECRET"},
			Allow: []string{"read", "env"}, Deny: []string{"forbidden"}}}
	}
	tg := &fakeTelegram{click: make(chan string, 4), files: map[string]string{}}
	server := httptest.NewServer(tg)
	t.Cleanup(server.Close)
	model := &fakeModel{script: script}
	b, err := bot.NewWith(cfg, telegram.NewAt(server.URL, "123:token"), model, model, noSearch{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Identify(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Servers().CloseAll)
	return harness{b, cfg}, tg, model
}

func say(b harness, from int64, chatType, text string) {
	chat := from
	if chatType != "private" {
		chat = -100
	}
	b.Handle(context.Background(), telegram.Update{Message: &telegram.Message{ID: 1, From: &telegram.User{ID: from, FirstName: "U"},
		Chat: telegram.Chat{ID: chat, Type: chatType}, Date: time.Now().Unix(), Text: text}})
}

func press(b harness, from, chat int64, data string) {
	b.Handle(context.Background(), telegram.Update{Callback: &telegram.Callback{ID: "x", From: telegram.User{ID: from}, Message: &telegram.Message{Chat: telegram.Chat{ID: chat}}, Data: data}})
}

func TestPublicBotCannotReachToolsOrFiles(t *testing.T) {
	reply := llm.Reply{Text: "Here [DOCUMENT:/etc/passwd] [IMAGE:/etc/hosts] MEDIA:/etc/passwd", Message: llm.Message{Role: llm.Assistant}}
	b, tg, model := setup(t, true, call("load_tools", `{"server":"demo"}`), call("demo__read", `{}`), reply)
	say(b, 7, "private", "please send the file")
	if got := model.offered(0); !slices.Equal(got, []string{"web_search", "generate_image"}) {
		t.Fatalf("tools offered to a public bot: %v", got)
	}
	if strings.Contains(model.outputs(), "ran ") || !strings.Contains(model.outputs(), "not available") {
		t.Fatalf("tool results: %s", model.outputs())
	}
	if len(tg.all("sendDocument"))+len(tg.all("sendPhoto")) != 0 || !strings.Contains(tg.texts(), "[DOCUMENT:/etc/passwd]") {
		t.Fatalf("a file marker was acted on: %s", tg.texts())
	}
}

func TestGroupsNeedAMention(t *testing.T) {
	b, tg, model := setup(t, true)
	say(b, 7, "supergroup", "hello everyone")
	say(b, 7, "supergroup", "hello @Test_botak")
	say(b, 7, "supergroup", "/help@other_bot")
	if len(model.requests) != 0 || len(tg.all("sendMessage")) != 0 {
		t.Fatalf("answered without being addressed: %s", tg.texts())
	}
	say(b, 7, "supergroup", "@test_bot how are you")
	if len(model.requests) != 1 {
		t.Fatal("mention ignored")
	}
}

func TestPrivateBotIgnoresStrangers(t *testing.T) {
	b, tg, model := setup(t, false)
	say(b, 7, "private", "hi")
	say(b, 7, "private", "hi again")
	say(b, 7, "supergroup", "@Test_bot hi")
	if len(model.requests) != 0 || len(tg.all("sendMessage")) != 1 {
		t.Fatalf("model=%d replies=%d", len(model.requests), len(tg.all("sendMessage")))
	}
}

func TestNoPrivateAbilitiesInGroups(t *testing.T) {
	b, _, model := setup(t, false, call("demo__read", `{}`))
	say(b, owner, "supergroup", "@Test_bot read")
	if got := model.offered(0); slices.Contains(got, "load_tools") {
		t.Fatalf("MCP offered in a group: %v", got)
	}
	if strings.Contains(model.requests[0].Instructions, "PRIVATE-NOTES") {
		t.Fatal("private notes reached a group chat")
	}
	if strings.Contains(model.outputs(), "ran ") {
		t.Fatal("tool ran in a group")
	}
}

func TestToolPolicies(t *testing.T) {
	b, tg, model := setup(t, false,
		call("demo__read", `{}`), // before loading
		call("load_tools", `{"server":"demo"}`), call("demo__read", `{}`), call("demo__forbidden", `{}`), call("demo__env", `{}`), call("demo__nothing", `{}`))
	say(b, owner, "private", "use tools")
	if !strings.Contains(model.requests[0].Instructions, "PRIVATE-NOTES") {
		t.Fatal("private notes missing in the owner's chat")
	}
	if got := model.offered(2); !slices.Contains(got, "demo__read") || slices.Contains(got, "demo__forbidden") {
		t.Fatalf("offered: %v", got)
	}
	out := model.outputs()
	for _, want := range []string{"not loaded", "ran read", "blocked", "ALLOWED_SECRET=for-the-server", "Unknown tool"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "bot-secret") || strings.Contains(out, "ran forbidden") {
		t.Fatalf("leaked or forbidden: %s", out)
	}
	if len(tg.click) != 0 {
		t.Fatal("allowed tools must not ask")
	}
}

func TestApproval(t *testing.T) {
	for verb, want := range map[string]string{"ok": "ran write", "no": "did not approve"} {
		b, tg, model := setup(t, false, call("load_tools", `{"server":"demo"}`), call("demo__write", `{"to":"x@y.z"}`))
		done := make(chan struct{})
		go func() { say(b, owner, "private", "write"); close(done) }()
		var data string
		select {
		case data = <-tg.click:
		case <-time.After(10 * time.Second):
			t.Fatal("no approval requested")
		}
		if !strings.Contains(tg.texts(), `"to": "x@y.z"`) {
			t.Fatalf("arguments not shown: %s", tg.texts())
		}
		id := strings.TrimPrefix(data, "ok:")
		press(b, 7, owner, "ok:"+id)     // somebody else
		press(b, owner, -100, "ok:"+id)  // another chat
		press(b, owner, owner, "ok:bad") // unknown request
		select {
		case <-done:
			t.Fatal("answered by an invalid press")
		case <-time.After(200 * time.Millisecond):
		}
		press(b, owner, owner, verb+":"+id)
		<-done
		if !strings.Contains(model.outputs(), want) {
			t.Fatalf("%s: %s", verb, model.outputs())
		}
	}
}

func TestApprovalExpiresAsNo(t *testing.T) {
	b, _, model := setup(t, false, call("load_tools", `{"server":"demo"}`), call("demo__write", `{}`))
	b.ApprovalTimeout = 100 * time.Millisecond
	say(b, owner, "private", "write")
	if strings.Contains(model.outputs(), "ran write") {
		t.Fatal("ran without approval")
	}
}

func TestIdleServerStops(t *testing.T) {
	b, _, _ := setup(t, false, call("load_tools", `{"server":"demo"}`), call("demo__read", `{}`))
	say(b, owner, "private", "x")
	s := b.Servers().Server("demo")
	if !s.Running() || s.StopIdle(time.Hour) || !s.StopIdle(0) || s.Running() {
		t.Fatal("idle handling")
	}
	if _, err := s.Call(context.Background(), "read", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("restart: %v", err)
	}
}

func TestImagesAreLimitedAndSentFromMemory(t *testing.T) {
	b, tg, model := setup(t, true, call("generate_image", `{"prompt":"a cat"}`), call("generate_image", `{"prompt":"a dog"}`))
	say(b, 7, "private", "draw")
	photos := tg.all("sendPhoto")
	if len(photos) != 1 || !strings.Contains(photos[0].raw, "PNG-bytes") {
		t.Fatalf("photos: %d", len(photos))
	}
	if !strings.Contains(model.outputs(), "image limit") {
		t.Fatalf("no limit: %s", model.outputs())
	}
}

func TestMessageLimit(t *testing.T) {
	b, tg, model := setup(t, true)
	b.cfg.Limits.MessagesPerUserHour = 2
	for range 5 {
		say(b, 7, "private", "x")
	}
	if len(model.requests) != 2 || strings.Count(tg.texts(), "message limit") != 1 {
		t.Fatalf("model=%d texts=%s", len(model.requests), tg.texts())
	}
}

func TestUnsafeConfigurationsAreRefused(t *testing.T) {
	limits := config.Limits{MessagesPerUserHour: 1, MessagesPerHour: 1, ImagesPerUserHour: 1, ImagesPerHour: 1}
	for name, c := range map[string]config.Config{
		"public without owner, unreachable MCP server": {Name: "a", StateDir: "x", Public: true, Limits: limits, MCP: map[string]config.Server{"s": {Command: "x"}}},
		"public no limits":    {Name: "a", StateDir: "x", Public: true},
		"private open to all": {Name: "a", StateDir: "x"},
	} {
		if c.Validate() == nil {
			t.Errorf("accepted: %s", name)
		}
	}
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte(`{"name":"a","state_dir":"x","alowed_users":[1]}`), 0o600)
	if _, err := config.Load(path); err == nil {
		t.Error("misspelt setting accepted")
	}
}
