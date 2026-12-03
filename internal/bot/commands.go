package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/ahmadarif-lab/motebot/internal/config"
	"github.com/ahmadarif-lab/motebot/internal/mcp"
	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

const mcpHelp = `/mcp — list servers
/mcp tools <server> — tools and their policy
/mcp install <npm-package[@version]> [name] — install, after confirmation
/mcp remove <name> — remove an installed server
/mcp off <server> · /mcp on <server> — switch off or on
/mcp allow|ask|deny <server> <tool> — change one tool
/mcp public <server> <tool...> — open tools to everyone, after confirmation
/mcp private <server> [tool...] — owners only again (no tool = all)

API keys are never sent through Telegram. Store them on the server:
motebot mcp <bot> env <server> <VARIABLE>`

var policyName = map[config.Policy]string{config.Allow: "allow", config.Ask: "ask", config.Deny: "deny"}

// mcpCommand manages servers. Only the caller in onMessage may reach it: an
// owner, in a direct message, on a bot with chat commands on.
func (b *Bot) mcpCommand(ctx context.Context, to telegram.Target, user int64, args []string) {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	confirm := func(title string, details any) bool {
		raw, err := json.Marshal(details)
		return err == nil && b.ask(ctx, to, user, title, raw)
	}
	report := func(err error, done string) {
		if err != nil {
			b.say(ctx, to, "Failed: "+err.Error())
			return
		}
		b.say(ctx, to, done)
	}

	switch arg(0) {
	case "", "list":
		var lines []string
		for _, e := range b.mcp.List() {
			status := "on"
			if e.Off {
				status = "off"
			}
			origin := "configured"
			if !e.Configured {
				origin = e.Package
			}
			reach := "private"
			if n := len(e.PublicTools); n > 0 {
				reach = fmt.Sprintf("%d public tools", n)
			}
			lines = append(lines, fmt.Sprintf("• %s (%s, %s, %s)", e.Name, status, reach, origin))
		}
		if len(lines) == 0 {
			lines = []string{"No MCP servers yet."}
		}
		b.say(ctx, to, strings.Join(lines, "\n")+"\n\n"+mcpHelp)

	case "tools":
		server := b.mcp.Server(arg(1))
		if server == nil {
			b.say(ctx, to, "No such server, or it is switched off.")
			return
		}
		tools, err := server.Tools(ctx)
		if err != nil {
			report(err, "")
			return
		}
		var lines []string
		for _, t := range tools {
			line := fmt.Sprintf("%s — %s", t.Name, policyName[b.mcp.Policy(arg(1), t.Name)])
			if b.mcp.OpenToAll(arg(1), t.Name) {
				line += ", public"
			}
			lines = append(lines, line)
		}
		b.say(ctx, to, strings.Join(lines, "\n"))

	case "install":
		if arg(1) == "" {
			b.say(ctx, to, mcpHelp)
			return
		}
		candidate, err := b.mcp.Lookup(ctx, arg(1), arg(2))
		if err != nil {
			report(err, "")
			return
		}
		if !confirm("INSTALL MCP SERVER. This package's code will run on the server with access to this bot's data. Install only from publishers you trust.", candidate) {
			return
		}
		log.Printf("mcp install: %s@%s as %s", candidate.Package, candidate.Version, candidate.Server)
		tools, err := b.mcp.Install(ctx, candidate)
		done := fmt.Sprintf("%s is installed with %d tools. Every tool asks for approval until you change it.", candidate.Server, len(tools))
		if len(tools) == 0 {
			done = candidate.Server + " is installed but does not start yet; it may need an API key (store it on the server)."
		}
		report(err, done)

	case "remove":
		if !confirm("Remove this MCP server and its files?", map[string]string{"server": arg(1)}) {
			return
		}
		log.Printf("mcp remove: %s", arg(1))
		report(b.mcp.Remove(arg(1)), arg(1)+" removed.")

	case "on", "off":
		log.Printf("mcp %s: %s", arg(0), arg(1))
		report(b.mcp.Switch(arg(1), arg(0) == "on"), arg(1)+" is now "+arg(0)+".")

	case "public":
		server := b.mcp.Server(arg(1))
		if server == nil || len(args) < 3 {
			b.say(ctx, to, "Usage: /mcp public <server> <tool...> (the server must be on).")
			return
		}
		tools := args[2:]
		known, err := server.Tools(ctx)
		if err != nil {
			report(err, "")
			return
		}
		for _, name := range tools {
			if !slices.ContainsFunc(known, func(t mcp.Tool) bool { return t.Name == name }) {
				report(fmt.Errorf("%s has no tool %s", arg(1), name), "")
				return
			}
		}
		if !confirm("OPEN TO EVERYONE. Anyone who can talk to this bot, also in groups, will run these tools without approval, with your keys.", map[string]any{"server": arg(1), "tools": tools}) {
			return
		}
		log.Printf("mcp public: %s %v", arg(1), tools)
		report(b.mcp.SetPublic(arg(1), tools), strings.Join(tools, ", ")+" of "+arg(1)+" are now public.")

	case "private":
		if arg(1) == "" {
			b.say(ctx, to, mcpHelp)
			return
		}
		log.Printf("mcp private: %s", arg(1))
		var tools []string
		if len(args) > 2 {
			tools = args[2:]
		}
		report(b.mcp.SetPrivate(arg(1), tools), arg(1)+" updated: the chosen tools are for owners only.")

	case "allow", "ask", "deny":
		if arg(1) == "" || arg(2) == "" {
			b.say(ctx, to, mcpHelp)
			return
		}
		// Making a tool run without asking is confirmed; tightening is not.
		if arg(0) == "allow" && !confirm("Let this tool run WITHOUT asking?", map[string]string{"server": arg(1), "tool": arg(2)}) {
			return
		}
		log.Printf("mcp policy: %s__%s = %s", arg(1), arg(2), arg(0))
		report(b.mcp.SetPolicy(arg(1), arg(2), arg(0)), arg(1)+" "+arg(2)+": "+arg(0))

	default:
		b.say(ctx, to, mcpHelp)
	}
}
