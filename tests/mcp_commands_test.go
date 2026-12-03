package tests

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/config"
)

// fakeNode provides "npm" and "node": npm view/install of one package whose
// program is this test binary acting as an MCP server.
func fakeNode(t *testing.T) string {
	dir := t.TempDir()
	npm := `#!/bin/sh
if [ "$1" = view ]; then
  echo '{"name":"demo-pkg-mcp","version":"1.2.3","description":"d","_npmUser.name":"someone","time":{"1.2.3":"2026-01-01"},"repository.url":"git+https://example.invalid/x"}'
  exit 0
fi
printf '%s\n' "$@" > "$3/args"
mkdir -p "$3/node_modules/demo-pkg-mcp"
echo '{"bin":{"demo-pkg-mcp":"run.js"}}' > "$3/node_modules/demo-pkg-mcp/package.json"
`
	node := "#!/bin/sh\nMCP_HELPER=1 exec " + os.Args[0] + "\n"
	for name, body := range map[string]string{"npm": npm, "node": node} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// command types a message and presses the given button if one is offered.
func command(t *testing.T, b harness, tg *fakeTelegram, from int64, chatType, text, press_ string) {
	t.Helper()
	done := make(chan struct{})
	go func() { say(b, from, chatType, text); close(done) }()
	for {
		select {
		case <-done:
			return
		case data := <-tg.click:
			press(b, from, from, press_+":"+strings.TrimPrefix(data, "ok:"))
		case <-time.After(20 * time.Second):
			t.Fatalf("command hung: %s", text)
		}
	}
}

func TestInstallAndRemoveByCommand(t *testing.T) {
	b, tg, model := setup(t, false)
	b.cfg.NodeDir = fakeNode(t)

	for _, who := range []struct {
		from int64
		chat string
	}{{7, "private"}, {owner, "supergroup"}} {
		command(t, b, tg, who.from, who.chat, "/mcp@Test_bot install demo-pkg-mcp", "ok")
	}
	if strings.Contains(tg.texts(), "INSTALL MCP") {
		t.Fatal("a stranger or a group reached /mcp install")
	}
	for _, bad := range []string{"https://x.invalid/a.tgz", "../x", "git+ssh://x", "a;rm", "-g"} {
		command(t, b, tg, owner, "private", "/mcp install "+bad, "ok")
	}
	if strings.Contains(tg.texts(), "INSTALL MCP") {
		t.Fatalf("a non-registry package was accepted: %s", tg.texts())
	}
	command(t, b, tg, owner, "private", "/mcp install demo-pkg-mcp", "no")
	if len(b.Servers().List()) != 1 {
		t.Fatal("installed without confirmation")
	}
	command(t, b, tg, owner, "private", "/mcp install demo-pkg-mcp", "ok")
	if !strings.Contains(tg.texts(), `"version": "1.2.3"`) || !strings.Contains(tg.texts(), "demopkg is installed with 4 tools") {
		t.Fatalf("install: %s", tg.texts())
	}
	args, _ := os.ReadFile(filepath.Join(b.cfg.StateDir, "mcp-packages", "demopkg", "args"))
	if !strings.Contains(string(args), "--ignore-scripts") || !strings.Contains(string(args), "demo-pkg-mcp@1.2.3") {
		t.Fatalf("npm arguments: %s", args)
	}
	if b.Servers().Policy("demopkg", "read") != config.Ask {
		t.Fatal("a new server must ask")
	}

	command(t, b, tg, owner, "private", "/mcp allow demopkg read", "no")
	if b.Servers().Policy("demopkg", "read") != config.Ask {
		t.Fatal("allowed without confirmation")
	}
	command(t, b, tg, owner, "private", "/mcp allow demopkg read", "ok")
	command(t, b, tg, owner, "private", "/mcp allow demo forbidden", "ok") // denied in the configuration
	if b.Servers().Policy("demopkg", "read") != config.Allow || b.Servers().Policy("demo", "forbidden") != config.Deny {
		t.Fatal("policies")
	}

	command(t, b, tg, owner, "private", "/mcp off demopkg", "ok")
	model.script = nil
	say(b, owner, "private", "hi")
	if strings.Contains(string(model.requests[len(model.requests)-1].Tools[len(model.requests[len(model.requests)-1].Tools)-1].Parameters), "demopkg") || b.Servers().Server("demopkg") != nil {
		t.Fatal("a switched-off server is still offered")
	}
	if err := b.Servers().SetEnv("demopkg", "NODE_OPTIONS", "--require x"); err == nil {
		t.Fatal("loader variable accepted")
	}
	command(t, b, tg, owner, "private", "/mcp remove demo", "ok") // configured: cannot be removed
	command(t, b, tg, owner, "private", "/mcp remove demopkg", "ok")
	if got := b.Servers().List(); len(got) != 1 || got[0].Name != "demo" {
		t.Fatalf("after remove: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(b.cfg.StateDir, "mcp-packages", "demopkg")); !os.IsNotExist(err) {
		t.Fatal("files left behind")
	}
}

func TestModelCannotManageServers(t *testing.T) {
	b, tg, model := setup(t, false, call("mcp_install", `{"package":"x"}`), call("load_tools", `{"server":"x"}`))
	b.cfg.NodeDir = fakeNode(t)
	say(b, owner, "private", "please install package x")
	if got := model.offered(0); slices.ContainsFunc(got, func(n string) bool { return strings.Contains(n, "install") }) {
		t.Fatalf("offered: %v", got)
	}
	if len(b.Servers().List()) != 1 || strings.Contains(tg.texts(), "INSTALL MCP") {
		t.Fatal("the model changed the servers")
	}
}

func TestPublicBotHasNoServerCommands(t *testing.T) {
	b, tg, _ := setup(t, true)
	say(b, 7, "private", "/mcp")
	say(b, 7, "private", "/mcp install demo-pkg-mcp")
	if len(tg.all("sendMessage")) != 0 || len(b.Servers().List()) != 0 {
		t.Fatalf("public bot answered: %s", tg.texts())
	}
}
