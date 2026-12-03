// Command motebot is a small Telegram AI assistant. One program serves different
// bots through different configuration files; each bot runs as its own service.
//
//	motebot -config bot.json          run the bot
//	motebot -config bot.json login    sign in with ChatGPT (Codex subscription)
//	motebot -config x.json mcp env <server> <KEY>   store a secret for an installed MCP server (read from stdin)
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/ahmadarif-lab/motebot/internal/bot"
	"github.com/ahmadarif-lab/motebot/internal/codex"
	"github.com/ahmadarif-lab/motebot/internal/config"
	"github.com/ahmadarif-lab/motebot/internal/console"
)

func main() {
	log.SetFlags(0) // the journal already adds timestamps
	path := flag.String("config", "config.json", "configuration file")
	flag.Parse()
	cfg, err := config.Load(*path)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	auth := codex.NewAuth(filepath.Join(cfg.StateDir, "auth.json"))
	switch flag.Arg(0) {
	case "login":
		err = auth.Login(ctx, os.Stdout)
	case "mcp":
		err = console.MCP(cfg, flag.Args()[1:], os.Stdin, os.Stdout)
	case "", "run":
		var b *bot.Bot
		if b, err = bot.New(cfg, auth); err == nil {
			err = b.Run(ctx)
		}
	default:
		log.Fatalf("unknown command %q", flag.Arg(0))
	}
	if err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}
