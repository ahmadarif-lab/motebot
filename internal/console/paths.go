// Package console holds the commands run on the server: onboarding, the system
// service and MCP servers.
package console

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ahmadarif-lab/motebot/internal/config"
)

// SystemDir is where the settings of installed bots live.
const SystemDir = "/etc/motebot"

// Bot locates the files of one bot.
type Bot struct{ Dir, Name string }

func (b Bot) Config() string        { return filepath.Join(b.Dir, b.Name+".json") }
func (b Bot) Env() string           { return filepath.Join(b.Dir, b.Name+".env") }
func (b Bot) Prompt() string        { return filepath.Join(b.Dir, b.Name+".prompt.md") }
func (b Bot) PrivatePrompt() string { return filepath.Join(b.Dir, b.Name+".private.md") }
func (b Bot) User() string          { return "motebot-" + b.Name }
func (b Bot) Unit() string          { return "motebot@" + b.Name }

func (b Bot) DefaultStateDir() string {
	if b.Dir == SystemDir {
		return "/var/lib/motebot-" + b.Name
	}
	return filepath.Join(b.Dir, b.Name+".state")
}

func NewBot(dir, name string) (Bot, error) {
	if !config.BotName.MatchString(name) {
		return Bot{}, errors.New("a bot name uses lowercase letters and digits, at most 20")
	}
	abs, err := filepath.Abs(dir)
	return Bot{abs, name}, err
}

// Load reads the bot's secrets (when readable) and its configuration.
func (b Bot) Load() (*config.Config, error) {
	values, err := ReadEnv(b.Env())
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
		return nil, err
	}
	for k, v := range values {
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
	return config.Load(b.Config())
}

// ReadEnv reads KEY="value" lines in the form systemd's EnvironmentFile uses.
func ReadEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return map[string]string{}, err
	}
	defer f.Close()
	out := map[string]string{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		key, value, found := strings.Cut(line, "=")
		if !found || strings.HasPrefix(line, "#") {
			continue
		}
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(value[1 : len(value)-1])
		}
		out[strings.TrimSpace(key)] = value
	}
	return out, scanner.Err()
}

// WriteEnv stores secrets in a file only its owner can read.
func WriteEnv(path string, values map[string]string) error {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out strings.Builder
	out.WriteString("# Secrets of one bot. Keep this file private.\n")
	for _, k := range keys {
		v := values[k]
		if v == "" {
			continue
		}
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("%s contains a line break", k)
		}
		fmt.Fprintf(&out, "%s=\"%s\"\n", k, strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v))
	}
	return writeFile(path, []byte(out.String()), 0o600)
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
