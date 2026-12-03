package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/config"
	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

const defaultPrompt = "You are a helpful assistant on Telegram. Reply in the user's language, briefly and directly. Say so when you do not know.\n"

// Onboard creates or changes a bot's settings by asking questions. Running it
// again keeps every value that is not changed.
func Onboard(ctx context.Context, b Bot, in io.Reader, out io.Writer) error {
	cfg := &config.Config{Name: b.Name, StateDir: b.DefaultStateDir(), Provider: "codex", Search: true}
	existing := false
	if raw, err := os.ReadFile(b.Config()); err == nil {
		if cfg, err = config.Parse(raw); err != nil {
			return fmt.Errorf("%s: %w", b.Config(), err)
		}
		existing = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	env, err := ReadEnv(b.Env())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(b.Dir, 0o755); err != nil {
		return err
	}
	a := newAsker(in, out)

	fmt.Fprintf(out, "Setting up %q in %s. Press Enter to keep the value in brackets.\n\n", b.Name, b.Dir)
	cfg.Public = a.yes("Public bot (answers anyone)?", cfg.Public)
	var current []string
	for _, id := range cfg.AllowedUsers {
		current = append(current, strconv.FormatInt(id, 10))
	}
	question := "Telegram user ids allowed to use it (comma separated)"
	if cfg.Public {
		question = "Your Telegram user id as owner (optional; needed to manage it from chat)"
	}
	cfg.AllowedUsers = nil
	for _, part := range strings.FieldsFunc(a.text(question, strings.Join(current, ",")), func(r rune) bool { return r == ',' || r == ' ' }) {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			return fmt.Errorf("%q is not a user id", part)
		}
		cfg.AllowedUsers = append(cfg.AllowedUsers, id)
	}
	owned := len(cfg.AllowedUsers) > 0

	providers := []string{"codex", "deepseek", "zai", "openai"}
	previous := cfg.Provider
	cfg.Provider = a.text("Model provider (codex = ChatGPT sign-in; deepseek, zai, openai = API key)", cfg.Provider)
	if !slices.Contains(providers, cfg.Provider) {
		return fmt.Errorf("unknown provider %q", cfg.Provider)
	}
	info := config.Providers[cfg.Provider]
	if cfg.Provider != previous || !existing {
		cfg.Model, cfg.BaseURL = info.Model, ""
	}
	cfg.Model = a.text("Model", cfg.Model)
	if cfg.Provider != "codex" {
		base := cfg.BaseURL
		if base == "" {
			base = info.BaseURL
		}
		if base = a.text("API base URL", base); base != info.BaseURL {
			cfg.BaseURL = base
		} else {
			cfg.BaseURL = ""
		}
		env[info.KeyEnv] = a.secret(info.KeyEnv, env[info.KeyEnv])
	}
	cfg.Effort = a.text("Reasoning effort (low, medium, high, max)", or(cfg.Effort, "medium"))

	env["TELEGRAM_BOT_TOKEN"] = a.secret("Telegram bot token (from @BotFather)", env["TELEGRAM_BOT_TOKEN"])
	if token := env["TELEGRAM_BOT_TOKEN"]; token != "" && a.err == nil {
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		me, err := telegram.New(token).Me(check)
		cancel()
		if err != nil {
			fmt.Fprintf(out, "Warning: Telegram did not accept the token: %v\n", err)
		} else {
			fmt.Fprintf(out, "Token belongs to @%s.\n", me.Username)
		}
	}
	if cfg.Search = a.yes("Web search (Brave Search API)?", cfg.Search); cfg.Search {
		env["BRAVE_API_KEY"] = a.secret("BRAVE_API_KEY", env["BRAVE_API_KEY"])
	}
	cfg.Images = a.yes("Image generation (needs a ChatGPT sign-in)?", cfg.Images)
	cfg.Timezone = a.text("Time zone (for example Asia/Jakarta; empty = server's)", cfg.Timezone)

	if cfg.Public {
		number := func(question string, current, fallback int) int {
			if current <= 0 {
				current = fallback
			}
			n, err := strconv.Atoi(a.text(question, strconv.Itoa(current)))
			if err != nil || n <= 0 {
				return current
			}
			return n
		}
		l := &cfg.Limits
		l.MessagesPerUserHour = number("Messages per user per hour", l.MessagesPerUserHour, 30)
		l.MessagesPerHour = number("Messages per hour, all users", l.MessagesPerHour, 200)
		if cfg.Images {
			l.ImagesPerUserHour = number("Images per user per hour", l.ImagesPerUserHour, 5)
			l.ImagesPerHour = number("Images per hour, all users", l.ImagesPerHour, 30)
		}
		if len(cfg.MCP) > 0 {
			l.ToolCallsPerUserHour = number("Public MCP tool calls per user per hour", l.ToolCallsPerUserHour, 20)
			l.ToolCallsPerHour = number("Public MCP tool calls per hour, all users", l.ToolCallsPerHour, 200)
		}
		if l.ToolRounds <= 0 {
			l.ToolRounds = 6
		}
	} else if cfg.Limits.ToolRounds <= 0 {
		cfg.Limits.ToolRounds = 16
	}
	if owned {
		cfg.MCPChatCommands = a.yes("Manage MCP servers from Telegram with /mcp?", cfg.MCPChatCommands || !existing)
	} else {
		cfg.MCPChatCommands, cfg.PrivatePromptFiles = false, nil
	}
	if node, err := exec.LookPath("node"); err == nil && cfg.NodeDir == "" {
		cfg.NodeDir = filepath.Dir(node)
	}
	cfg.NodeDir = a.text("Folder with node and npm (for MCP packages)", cfg.NodeDir)
	packages := strings.Fields(a.text("MCP packages from npm to add now (space separated, empty = none)", ""))
	if a.err != nil {
		return a.err
	}

	// Prompt files are written once and then belong to the user.
	create := func(path, text string) error {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		return os.WriteFile(path, []byte(text), 0o600)
	}
	if len(cfg.PromptFiles) == 0 {
		cfg.PromptFiles = []string{b.Prompt()}
		if err := create(b.Prompt(), defaultPrompt); err != nil {
			return err
		}
	}
	if owned && len(cfg.PrivatePromptFiles) == 0 {
		cfg.PrivatePromptFiles = []string{b.PrivatePrompt()}
		if err := create(b.PrivatePrompt(), "# Notes used only in your direct messages with the bot.\n"); err != nil {
			return err
		}
	}
	checked := *cfg
	checked.Defaults()
	if err := checked.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(b.Config(), append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err := WriteEnv(b.Env(), env); err != nil {
		return err
	}
	if err := Permissions(b, &checked); err != nil {
		return err
	}
	fmt.Fprintf(out, "\nSaved %s and %s. Edit the prompt in %s.\n", b.Config(), b.Env(), cfg.PromptFiles[0])

	needsLogin := false
	if cfg.Provider == "codex" || cfg.Images {
		_, err := os.Stat(AuthFile(cfg.StateDir))
		needsLogin = err != nil
	}
	service := runtime.GOOS == "linux" && os.Geteuid() == 0 && b.Dir == SystemDir
	if !service {
		if needsLogin {
			fmt.Fprintf(out, "Sign in:  motebot -dir %s login %s\n", b.Dir, b.Name)
		}
		for _, p := range packages {
			fmt.Fprintf(out, "Add MCP:  motebot -dir %s mcp %s add %s\n", b.Dir, b.Name, p)
		}
		fmt.Fprintf(out, "Run:      motebot -dir %s run %s\n", b.Dir, b.Name)
		return nil
	}
	if !a.yes("Install and start it as a system service now?", true) {
		fmt.Fprintf(out, "Later:  sudo motebot service install %s\n", b.Name)
		return a.err
	}
	if err := install(b, out); err != nil {
		return err
	}
	// The remaining steps run as the bot's user and ask their own questions, so
	// they share this input without buffering ahead of it.
	rest := io.MultiReader(a.reader)
	for _, p := range packages {
		if err := MCP(ctx, b, []string{"add", p}, rest, out); err != nil {
			fmt.Fprintf(out, "Adding %s failed: %v\n", p, err)
		}
	}
	if needsLogin {
		if err := Login(ctx, b, out); err != nil {
			return fmt.Errorf("sign-in failed (retry with: sudo motebot login %s): %w", b.Name, err)
		}
	}
	return run(out, "systemctl", "restart", b.Unit())
}

func or(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
