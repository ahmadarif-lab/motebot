package console

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// asOwner reruns the current command as the user that owns the bot's state when
// started as root, so that third-party code (npm, MCP servers) never runs as
// root and the files stay readable by the service. It reports whether it did.
func asOwner(b Bot, stateDir string, args []string) (bool, error) {
	if os.Geteuid() != 0 {
		return false, nil
	}
	account, err := user.Lookup(b.User())
	if err != nil {
		return false, errors.New("install the service first: motebot service install " + b.Name)
	}
	uid, _ := strconv.ParseUint(account.Uid, 10, 32)
	gid, _ := strconv.ParseUint(account.Gid, 10, 32)
	program := installedBinary // readable by the service user, wherever this one was started
	if _, err := os.Stat(program); err != nil {
		program = "/proc/self/exe"
	}
	cmd := exec.Command(program, args...)
	cmd.Dir = stateDir
	cmd.Env = append(os.Environ(), "HOME="+stateDir, "MOTEBOT_DROPPED=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
	return true, cmd.Run()
}
