package console

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/ahmadarif-lab/motebot/internal/codex"
)

// AuthFile is where a bot keeps its own ChatGPT sign-in.
func AuthFile(stateDir string) string { return filepath.Join(stateDir, "auth.json") }

// Login signs the bot in with ChatGPT.
func Login(ctx context.Context, b Bot, out io.Writer) error {
	cfg, err := b.Load()
	if err != nil {
		return err
	}
	if dropped, err := asOwner(b, cfg.StateDir, []string{"-dir", b.Dir, "login", b.Name}); dropped || err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	out.Write([]byte("On a remote server, first forward the callback port from your computer:\n  ssh -L 1455:127.0.0.1:1455 <server>\n\n"))
	return codex.NewAuth(AuthFile(cfg.StateDir)).Login(ctx, out)
}
