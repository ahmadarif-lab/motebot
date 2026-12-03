// Package console holds the commands run on the server.
package console

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ahmadarif-lab/motebot/internal/config"
	"github.com/ahmadarif-lab/motebot/internal/mcp"
)

// MCP handles "mcp list" and "mcp env <server> <KEY>"; the value is read from
// standard input so it never appears in the process list or shell history.
func MCP(cfg *config.Config, args []string, in io.Reader, out io.Writer) error {
	r := mcp.NewRegistry(cfg)
	switch {
	case len(args) == 1 && args[0] == "list":
		for _, e := range r.List() {
			fmt.Fprintf(out, "%s\toff=%v\t%s\n", e.Name, e.Off, e.Description)
		}
		return nil
	case len(args) == 3 && args[0] == "env":
		fmt.Fprint(out, "value (empty removes it): ")
		value, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if err := r.SetEnv(args[1], args[2], strings.TrimRight(value, "\r\n")); err != nil {
			return err
		}
		fmt.Fprintln(out, "saved")
		return nil
	}
	return errors.New("usage: mcp list | mcp env <server> <KEY>")
}
