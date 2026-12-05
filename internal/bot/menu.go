package bot

import (
	"context"
	"log"
	"strings"

	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

// commands lists what can be typed, for an owner's direct chat or for anyone.
func (b *Bot) commands(owner bool) []telegram.Command {
	out := []telegram.Command{
		{Command: "help", Description: "What I can do"},
		{Command: "reset", Description: "Start a new conversation"},
	}
	if owner && b.cfg.MCPChatCommands {
		out = append(out, telegram.Command{Command: "mcp", Description: "Manage tool servers"})
	}
	return out
}

// PublishCommands replaces the command menu stored by Telegram, including what
// an earlier program using the same bot left there. Failures only affect the
// menu, so they are logged and ignored.
func (b *Bot) PublishCommands(ctx context.Context) {
	note := func(what string, err error) {
		if err != nil && ctx.Err() == nil {
			log.Printf("command menu (%s): %v", what, err)
		}
	}
	for _, scope := range []string{"all_private_chats", "all_group_chats", "all_chat_administrators"} {
		note(scope, b.tg.DeleteCommands(ctx, telegram.Scope{Type: scope}))
	}
	note("default", b.tg.SetCommands(ctx, telegram.Scope{Type: "default"}, b.commands(false)))
	for _, id := range b.cfg.AllowedUsers {
		// Fails until that user has written to the bot once.
		note("owner", b.tg.SetCommands(ctx, telegram.Scope{Type: "chat", ChatID: id}, b.commands(true)))
	}
	note("button", b.tg.UseCommandMenu(ctx))
}

func (b *Bot) help(owner bool) string {
	abilities := []string{"answer questions"}
	if b.cfg.Search {
		abilities = append(abilities, "search the web")
	}
	if b.cfg.Images {
		abilities = append(abilities, "create images")
	}
	lines := []string{"I can " + strings.Join(abilities, ", ") + ".", readable, "In groups, mention me or reply to my message.", "", "Commands:"}
	for _, c := range b.commands(owner) {
		lines = append(lines, "/"+c.Command+" — "+c.Description)
	}
	return strings.Join(lines, "\n")
}
