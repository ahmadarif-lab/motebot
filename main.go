// Command motebot is a very small AI assistant for Telegram. One program serves
// several bots; each has its own settings and runs as its own service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	_ "time/tzdata" // time zones work on minimal systems

	"github.com/ahmadarif-lab/motebot/internal/bot"
	"github.com/ahmadarif-lab/motebot/internal/codex"
	"github.com/ahmadarif-lab/motebot/internal/console"
)

var version = "dev"

const usage = `motebot — a very small AI assistant for Telegram

  motebot onboard <bot>              create or change a bot's settings
  motebot run <bot>                  run it in the foreground
  motebot login <bot>                sign in with ChatGPT (codex provider, images)
  motebot service <action> <bot>     install, uninstall, start, stop, restart, status, logs
  motebot mcp <bot> <action>         manage MCP servers
  motebot version

Options:
  -dir <folder>   where the settings live (default /etc/motebot, or $MOTEBOT_DIR)`

func main() {
	log.SetFlags(0) // the journal already adds timestamps
	fallback := console.SystemDir
	if d := os.Getenv("MOTEBOT_DIR"); d != "" {
		fallback = d
	}
	dir := flag.String("dir", fallback, "folder with the settings")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := dispatch(ctx, *dir, flag.Args()); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func dispatch(ctx context.Context, dir string, args []string) error {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	target := func(i int) (console.Bot, error) { return console.NewBot(dir, arg(i)) }
	switch arg(0) {
	case "version":
		fmt.Println("motebot", version)
		return nil
	case "onboard":
		b, err := target(1)
		if err != nil {
			return err
		}
		return console.Onboard(ctx, b, os.Stdin, os.Stdout)
	case "login":
		b, err := target(1)
		if err != nil {
			return err
		}
		return console.Login(ctx, b, os.Stdout)
	case "service":
		b, err := target(2)
		if err != nil {
			return err
		}
		return console.Service(b, arg(1), os.Stdout)
	case "mcp":
		b, err := target(1)
		if err != nil {
			return err
		}
		return console.MCP(ctx, b, args[2:], os.Stdin, os.Stdout)
	case "run":
		b, err := target(1)
		if err != nil {
			return err
		}
		cfg, err := b.Load()
		if err != nil {
			return err
		}
		m, err := bot.New(cfg, codex.NewAuth(console.AuthFile(cfg.StateDir)))
		if err != nil {
			return err
		}
		return m.Run(ctx)
	}
	flag.Usage()
	return errors.New("unknown command")
}
