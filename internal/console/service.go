package console

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/ahmadarif-lab/motebot/deploy"
	"github.com/ahmadarif-lab/motebot/internal/config"
)

const (
	installedBinary = "/opt/motebot/motebot"
	unitPath        = "/etc/systemd/system/motebot@.service"
)

func run(out io.Writer, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

func needRoot(b Bot) error {
	switch {
	case runtime.GOOS != "linux":
		return errors.New("services are managed with systemd, on Linux")
	case os.Geteuid() != 0:
		return errors.New("run this with sudo")
	case b.Dir != SystemDir:
		return errors.New("a service reads its settings from " + SystemDir)
	}
	return nil
}

// Service manages the systemd instance of one bot.
func Service(b Bot, action string, out io.Writer) error {
	switch action {
	case "status":
		return run(out, "systemctl", "--no-pager", "status", b.Unit())
	case "logs":
		return run(out, "journalctl", "--no-pager", "-n", "100", "-u", b.Unit())
	}
	if err := needRoot(b); err != nil {
		return err
	}
	switch action {
	case "install":
		return install(b, out)
	case "start", "stop", "restart":
		return run(out, "systemctl", action, b.Unit())
	case "uninstall":
		// Settings and data stay, so the bot can be installed again.
		if err := run(out, "systemctl", "disable", "--now", b.Unit()); err != nil {
			return err
		}
		fmt.Fprintf(out, "Service removed. Settings stay in %s and data in %s.\n", b.Dir, b.DefaultStateDir())
		return nil
	}
	return errors.New("actions: install, uninstall, start, stop, restart, status, logs")
}

func install(b Bot, out io.Writer) error {
	cfg, err := b.Load()
	if err != nil {
		return err
	}
	if cfg.StateDir != b.DefaultStateDir() {
		return fmt.Errorf("state_dir of a service must be %s", b.DefaultStateDir())
	}
	if _, err := user.Lookup(b.User()); err != nil {
		if err := run(out, "useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", b.User()); err != nil {
			return fmt.Errorf("creating the user: %w", err)
		}
	}
	if err := copySelf(); err != nil {
		return err
	}
	if err := writeFile(unitPath, deploy.Unit, 0o644); err != nil {
		return err
	}
	// A public bot is small; a private one also runs MCP servers.
	memory := "800M"
	if cfg.Public && len(cfg.MCP) == 0 && !cfg.MCPChatCommands {
		memory = "200M"
	}
	dropIn := "/etc/systemd/system/" + b.Unit() + ".service.d"
	if err := os.MkdirAll(dropIn, 0o755); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dropIn, "memory.conf"), []byte("[Service]\nMemoryMax="+memory+"\n"), 0o644); err != nil {
		return err
	}
	if err := Permissions(b, cfg); err != nil {
		return err
	}
	if err := run(out, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := run(out, "systemctl", "enable", b.Unit()); err != nil {
		return err
	}
	fmt.Fprintf(out, "Installed %s (user %s).\n", b.Unit(), b.User())
	return nil
}

func copySelf() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self == installedBinary {
		return nil
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(installedBinary), 0o755); err != nil {
		return err
	}
	return writeFile(installedBinary, data, 0o755)
}

// Permissions gives the bot's user what it must read and nothing more: it can
// read its settings and prompts, systemd alone reads the secrets, and only the
// state folder is writable.
func Permissions(b Bot, cfg *config.Config) error {
	account, err := user.Lookup(b.User())
	if err != nil || os.Geteuid() != 0 {
		return nil // no service yet
	}
	uid, _ := strconv.Atoi(account.Uid)
	gid, _ := strconv.Atoi(account.Gid)
	if err := os.Chmod(b.Dir, 0o755); err != nil {
		return err
	}
	readable := append([]string{b.Config()}, append(cfg.PromptFiles, cfg.PrivatePromptFiles...)...)
	for _, f := range readable {
		if filepath.Dir(f) != b.Dir {
			continue
		}
		if err := errors.Join(os.Chown(f, 0, gid), os.Chmod(f, 0o640)); err != nil {
			return err
		}
	}
	if err := errors.Join(os.Chown(b.Env(), 0, 0), os.Chmod(b.Env(), 0o600)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	return filepath.Walk(cfg.StateDir, func(path string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, uid, gid)
	})
}
