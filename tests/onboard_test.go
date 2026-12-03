package tests

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ahmadarif-lab/motebot/internal/console"
)

func onboard(t *testing.T, b console.Bot, answers ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := console.Onboard(context.Background(), b, strings.NewReader(strings.Join(answers, "\n")+"\n"), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return out.String()
}

func TestOnboardingCreatesAndChangesABot(t *testing.T) {
	b, err := console.NewBot(t.TempDir(), "helper")
	if err != nil {
		t.Fatal(err)
	}
	// private, user id, deepseek, model, base URL, key, effort, no token, no search, no images, zone, /mcp, node, packages
	out := onboard(t, b, "n", "42", "deepseek", "", "", `sk-"quoted"\key`, "", "", "n", "n", "Asia/Jakarta", "y", "", "")
	if strings.Contains(out, "quoted") {
		t.Fatal("a secret was printed")
	}
	for _, name := range []string{"DEEPSEEK_API_KEY", "TELEGRAM_BOT_TOKEN"} {
		os.Unsetenv(name)
	}
	cfg, err := b.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "deepseek" || cfg.Model != "deepseek-flash" || cfg.APIKey != `sk-"quoted"\key` || cfg.AllowedUsers[0] != 42 || !cfg.MCPChatCommands || cfg.Public {
		t.Fatalf("%+v", cfg)
	}
	info, _ := os.Stat(b.Env())
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("secrets file mode %v", info.Mode())
	}
	os.WriteFile(b.Prompt(), []byte("my own prompt"), 0o600)

	// Running it again keeps everything that is left empty and changes the rest.
	onboard(t, b, "", "", "zai", "", "", "zk", "high", "", "", "", "", "", "", "")
	os.Unsetenv("DEEPSEEK_API_KEY")
	cfg, err = b.Load()
	if err != nil {
		t.Fatal(err)
	}
	env, _ := console.ReadEnv(b.Env())
	prompt, _ := os.ReadFile(b.Prompt())
	if cfg.Provider != "zai" || cfg.Model != "glm-5.4" || cfg.Effort != "high" || cfg.Timezone != "Asia/Jakarta" || env["DEEPSEEK_API_KEY"] == "" || env["ZAI_API_KEY"] != "zk" || string(prompt) != "my own prompt" {
		t.Fatalf("%+v %v %s", cfg, env, prompt)
	}
}

func TestOnboardingAPublicBot(t *testing.T) {
	b, err := console.NewBot(t.TempDir(), "open")
	if err != nil {
		t.Fatal(err)
	}
	// public, no owner, codex, model, effort, no token, no search, images, zone, four limits, node, packages
	onboard(t, b, "y", "", "", "", "", "", "n", "y", "", "", "", "", "", "", "")
	cfg, err := b.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Public || len(cfg.MCP) != 0 || cfg.MCPChatCommands || cfg.Limits.MessagesPerUserHour != 30 || cfg.Limits.ImagesPerHour != 30 {
		t.Fatalf("%+v", cfg)
	}
	if _, err := console.NewBot(".", "../x"); err == nil {
		t.Fatal("unsafe name accepted")
	}
}
