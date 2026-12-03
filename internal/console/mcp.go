package console

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ahmadarif-lab/motebot/internal/mcp"
)

const mcpUsage = `usage: motebot mcp <bot> <action>
  list                         servers
  tools <server>               tools and their policy
  add <npm-package[@version]> [name]
  remove <name>
  on <server> | off <server>
  allow | ask | deny <server> <tool>
  public <server> <tool...>    open tools to everyone the bot talks to
  private <server> [tool...]   owners only again (no tool = all)
  env <server> <VARIABLE>      store a secret (value read from standard input)`

// MCP manages the servers of a bot.
func MCP(ctx context.Context, b Bot, args []string, in io.Reader, out io.Writer) error {
	cfg, err := b.Load()
	if err != nil {
		return err
	}
	if dropped, err := asOwner(b, cfg.StateDir, append([]string{"-dir", b.Dir, "mcp", b.Name}, args...)); dropped || err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	r := mcp.NewRegistry(cfg)
	defer r.CloseAll()
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	reader := bufio.NewReader(in)
	line := func() (string, error) {
		s, err := reader.ReadString('\n')
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return strings.TrimRight(s, "\r\n"), err
	}

	switch {
	case arg(0) == "list":
		for _, e := range r.List() {
			fmt.Fprintf(out, "%s\ton=%v\tpublic tools=%d\t%s\n", e.Name, !e.Off, len(e.PublicTools), e.Description)
		}
		return nil
	case arg(0) == "tools" && arg(1) != "":
		server := r.Server(arg(1))
		if server == nil {
			return errors.New("no such server, or it is switched off")
		}
		tools, err := server.Tools(ctx)
		if err != nil {
			return err
		}
		names := map[int]string{0: "ask", 1: "allow", 2: "deny"}
		for _, t := range tools {
			open := ""
			if r.OpenToAll(arg(1), t.Name) {
				open = "\tpublic"
			}
			fmt.Fprintf(out, "%s\t%s%s\n", t.Name, names[int(r.Policy(arg(1), t.Name))], open)
		}
		return nil
	case arg(0) == "add" && arg(1) != "":
		candidate, err := r.Lookup(ctx, arg(1), arg(2))
		if err != nil {
			return err
		}
		details, _ := json.MarshalIndent(candidate, "", "  ")
		fmt.Fprintf(out, "%s\nIts code will run with access to this bot's data. Install? [y/N] ", details)
		if answer, err := line(); err != nil || !strings.EqualFold(answer, "y") {
			return errors.New("not installed")
		}
		tools, err := r.Install(ctx, candidate)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s installed with %d tools. Every tool asks for approval until you change it.\n", candidate.Server, len(tools))
		return nil
	case arg(0) == "remove" && arg(1) != "":
		return r.Remove(arg(1))
	case (arg(0) == "on" || arg(0) == "off") && arg(1) != "":
		return r.Switch(arg(1), arg(0) == "on")
	case arg(0) == "public" && arg(2) != "":
		fmt.Fprintf(out, "Anyone who can talk to this bot will run %s of %s without approval. Continue? [y/N] ", strings.Join(args[2:], ", "), arg(1))
		if answer, err := line(); err != nil || !strings.EqualFold(answer, "y") {
			return errors.New("nothing changed")
		}
		return r.SetPublic(arg(1), args[2:])
	case arg(0) == "private" && arg(1) != "":
		var tools []string
		if len(args) > 2 {
			tools = args[2:]
		}
		return r.SetPrivate(arg(1), tools)
	case (arg(0) == "allow" || arg(0) == "ask" || arg(0) == "deny") && arg(2) != "":
		return r.SetPolicy(arg(1), arg(2), arg(0))
	case arg(0) == "env" && arg(2) != "":
		restore := hide(in)
		fmt.Fprint(out, "value (empty removes it): ")
		value, err := line()
		restore()
		fmt.Fprintln(out)
		if err != nil {
			return err
		}
		return r.SetEnv(arg(1), arg(2), value)
	}
	return errors.New(mcpUsage)
}
