package tests

import (
	"slices"
	"strings"
	"testing"

	"github.com/ahmadarif-lab/motebot/internal/config"
)

const stranger = 7

// publicBot is a public bot with one owner and the demo server, whose tool
// "read" is open to everyone.
func publicBot(t *testing.T, b harness) {
	t.Setenv("MCP_HELPER", "1")
	b.cfg.AllowedUsers, b.cfg.MCPChatCommands = []int64{owner}, true
	b.cfg.MCP = map[string]config.Server{
		"demo":  {Command: helperCommand(t), PassEnv: []string{"MCP_HELPER"}, Allow: []string{"read"}, PublicTools: []string{"read"}},
		"notes": {Command: helperCommand(t), PassEnv: []string{"MCP_HELPER"}, Allow: []string{"read"}},
	}
	b.cfg.Limits.ToolCallsPerUserHour, b.cfg.Limits.ToolCallsPerHour = 100, 100
}

func TestStrangersOnlyGetOpenedTools(t *testing.T) {
	b, tg, model := setup(t, true,
		call("load_tools", `{"server":"demo"}`), call("demo__read", `{}`), call("demo__env", `{}`), call("demo__write", `{}`), call("load_tools", `{"server":"notes"}`), call("notes__read", `{}`))
	publicBot(t, b)
	say(b, stranger, "private", "use it")
	if got := model.offered(1); !slices.Contains(got, "demo__read") || slices.Contains(got, "demo__env") || slices.Contains(got, "demo__write") {
		t.Fatalf("offered to a stranger: %v", got)
	}
	if strings.Contains(string(model.requests[0].Tools[len(model.requests[0].Tools)-1].Parameters), "notes") {
		t.Fatal("a private server was listed")
	}
	out := model.outputs()
	if strings.Count(out, "ran read") != 1 || !strings.Contains(out, "1 tools of demo") || !strings.Contains(out, "Unknown server") || strings.Contains(out, "ran write") || strings.Contains(out, "ALLOWED_SECRET") {
		t.Fatalf("results: %s", out)
	}
	if len(tg.click) != 0 {
		t.Fatal("a stranger was asked to approve")
	}
}

func TestOwnerOfAPublicBotHasEverythingInDirectMessages(t *testing.T) {
	b, _, model := setup(t, true, call("load_tools", `{"server":"notes"}`), call("notes__read", `{}`))
	publicBot(t, b)
	b.cfg.Limits.MessagesPerUserHour = 1
	say(b, owner, "private", "one")
	if !strings.Contains(model.outputs(), "ran read") {
		t.Fatalf("owner could not use a private server: %s", model.outputs())
	}
	n := len(model.requests)
	say(b, owner, "private", "two")
	if len(model.requests) == n {
		t.Fatal("the owner was rate limited")
	}
	model.script = nil
	say(b, owner, "supergroup", "@Test_bot hi")
	if strings.Contains(string(model.requests[len(model.requests)-1].Tools[len(model.requests[len(model.requests)-1].Tools)-1].Parameters), "notes") {
		t.Fatal("the owner's private server appeared in a group")
	}
}

func TestOnlyTheOwnerOpensTools(t *testing.T) {
	b, tg, _ := setup(t, true)
	publicBot(t, b)
	command(t, b, tg, stranger, "private", "/mcp public notes read", "ok")
	command(t, b, tg, owner, "supergroup", "/mcp@Test_bot public notes read", "ok")
	if b.Servers().OpenToAll("notes", "read") || strings.Contains(tg.texts(), "OPEN TO EVERYONE") {
		t.Fatal("someone else changed what is public")
	}
	command(t, b, tg, owner, "private", "/mcp public notes read write", "no")
	command(t, b, tg, owner, "private", "/mcp public notes nothing", "ok")
	if b.Servers().OpenToAll("notes", "read") {
		t.Fatal("opened without confirmation")
	}
	command(t, b, tg, owner, "private", "/mcp public notes read write", "ok")
	if !b.Servers().OpenToAll("notes", "read") || !b.Servers().OpenToAll("notes", "write") {
		t.Fatalf("not opened: %s", tg.texts())
	}
	command(t, b, tg, owner, "private", "/mcp ask notes write", "ok") // asking closes it to strangers
	if b.Servers().OpenToAll("notes", "write") {
		t.Fatal("a tool that asks stayed public")
	}
	command(t, b, tg, owner, "private", "/mcp private demo", "ok")
	command(t, b, tg, owner, "private", "/mcp private notes read", "ok")
	if b.Servers().OpenToAll("demo", "read") || b.Servers().OpenToAll("notes", "read") {
		t.Fatal("not closed again")
	}
}

func TestInstalledServersStartPrivateAndCanBeOpened(t *testing.T) {
	b, tg, model := setup(t, true)
	publicBot(t, b)
	b.cfg.NodeDir = fakeNode(t)
	command(t, b, tg, owner, "private", "/mcp install demo-pkg-mcp", "ok")
	if b.Servers().OpenToAll("demopkg", "read") {
		t.Fatalf("a new server was open: %s", tg.texts())
	}
	command(t, b, tg, owner, "private", "/mcp public demopkg read", "ok")
	model.script = nil
	say(b, stranger, "private", "hi")
	if !strings.Contains(string(model.requests[len(model.requests)-1].Tools[len(model.requests[len(model.requests)-1].Tools)-1].Parameters), "demopkg") {
		t.Fatal("the opened server is not offered")
	}
}

func TestStrangersAreLimitedAndConfigurationIsChecked(t *testing.T) {
	read := call("demo__read", `{}`)
	b, _, model := setup(t, true, call("load_tools", `{"server":"demo"}`), read, read)
	publicBot(t, b)
	b.cfg.Limits.ToolCallsPerUserHour = 1
	say(b, stranger, "private", "twice")
	if strings.Count(model.outputs(), "ran read") != 1 || !strings.Contains(model.outputs(), "tool limit") {
		t.Fatalf("no limit: %s", model.outputs())
	}

	limits := config.Limits{MessagesPerUserHour: 1, MessagesPerHour: 1}
	bot := func(owners []int64, s config.Server) error {
		c := config.Config{Name: "a", StateDir: "x", Provider: "codex", Public: true, AllowedUsers: owners, Limits: limits, MCP: map[string]config.Server{"s": s}}
		return c.Validate()
	}
	if err := bot([]int64{owner}, config.Server{Command: "x"}); err != nil {
		t.Fatalf("a private server of an owned public bot was refused: %v", err)
	}
	if err := bot(nil, config.Server{Command: "x", Allow: []string{"a"}, PublicTools: []string{"a"}}); err != nil {
		t.Fatalf("a public server was refused: %v", err)
	}
	for name, err := range map[string]error{
		"unreachable server": bot(nil, config.Server{Command: "x"}),
		"public tool asks":   bot([]int64{owner}, config.Server{Command: "x", PublicTools: []string{"a"}}),
		"public tool denied": bot([]int64{owner}, config.Server{Command: "x", Allow: []string{"a"}, Deny: []string{"a"}, PublicTools: []string{"a"}}),
	} {
		if err == nil {
			t.Errorf("accepted: %s", name)
		}
	}
}
