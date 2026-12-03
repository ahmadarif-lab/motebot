package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/config"
)

// Installed is a server added with the install command.
type Installed struct {
	Package string            `json:"package"` // name@exact-version
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

// state is what commands may change. It lives in the bot's own folder; the
// configuration file stays read-only.
type state struct {
	Installed map[string]Installed         `json:"installed,omitempty"`
	Off       []string                     `json:"off,omitempty"`      // switched-off servers
	Policies  map[string]map[string]string `json:"policies,omitempty"` // server → tool → allow|ask|deny
	Public    map[string][]string          `json:"public,omitempty"`   // server → tools open to everyone; replaces the configured list
}

// Entry is one server as it currently stands.
type Entry struct {
	Name, Description, Package string
	Configured, Off            bool
	PublicTools                []string // open to everyone; empty = owners only
}

// Registry combines the servers of the configuration with installed ones.
type Registry struct {
	cfg  *config.Config
	path string

	mu      sync.Mutex
	running map[string]*Server
	spec    map[string]string // what each running object was built from
}

func NewRegistry(cfg *config.Config) *Registry {
	return &Registry{cfg: cfg, path: filepath.Join(cfg.StateDir, "mcp.json"), running: map[string]*Server{}, spec: map[string]string{}}
}

// load reads the state on every use, so commands run on the server take effect
// without a restart.
func (r *Registry) load() (state, error) {
	s := state{Installed: map[string]Installed{}, Policies: map[string]map[string]string{}, Public: map[string][]string{}}
	raw, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(raw, &s)
	if s.Installed == nil {
		s.Installed = map[string]Installed{}
	}
	if s.Policies == nil {
		s.Policies = map[string]map[string]string{}
	}
	if s.Public == nil {
		s.Public = map[string][]string{}
	}
	return s, err
}

func (r *Registry) change(edit func(*state) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.load()
	if err != nil {
		return err
	}
	if err := edit(&s); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(r.path+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(r.path+".tmp", r.path)
}

// List returns every server, sorted by name. Who may use one is decided per
// conversation, see OpenToAll.
func (r *Registry) List() []Entry {
	r.mu.Lock()
	s, err := r.load()
	r.mu.Unlock()
	if err != nil {
		return nil // an unreadable state file means no extra abilities
	}
	var out []Entry
	for name, c := range r.cfg.MCP {
		out = append(out, Entry{Name: name, Description: c.Description, Configured: true, Off: slices.Contains(s.Off, name), PublicTools: r.public(&s, name)})
	}
	for name, i := range s.Installed {
		if _, clash := r.cfg.MCP[name]; !clash {
			out = append(out, Entry{Name: name, Description: "package " + i.Package, Package: i.Package, Off: slices.Contains(s.Off, name), PublicTools: r.public(&s, name)})
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Server returns the usable server of that name, or nil.
func (r *Registry) Server(name string) *Server {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.load()
	if err != nil || slices.Contains(s.Off, name) {
		return nil
	}
	var o Options
	if c, ok := r.cfg.MCP[name]; ok {
		o = Options{Name: name, Command: c.Command, Args: c.Args, Env: r.env(c.Command)}
		for _, key := range c.PassEnv {
			if v, ok := os.LookupEnv(key); ok {
				o.Env = append(o.Env, key+"="+v)
			}
		}
	} else if i, ok := s.Installed[name]; ok {
		o = Options{Name: name, Command: i.Command, Args: i.Args, Env: r.env(i.Command)}
		keys := make([]string, 0, len(i.Env))
		for k := range i.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			o.Env = append(o.Env, k+"="+i.Env[k])
		}
	} else {
		return nil
	}
	o.CacheDir = r.cfg.StateDir
	spec := fmt.Sprintf("%q", append(append([]string{o.Command}, o.Args...), o.Env...))
	if r.running[name] == nil || r.spec[name] != spec {
		if old := r.running[name]; old != nil {
			go old.Close()
		}
		r.running[name], r.spec[name] = New(o), spec
	}
	return r.running[name]
}

// env is the base environment of a server: never the bot's own keys.
func (r *Registry) env(command string) []string {
	return []string{"HOME=" + r.cfg.StateDir, "LANG=C.UTF-8", "PATH=" + filepath.Dir(command) + ":/usr/local/bin:/usr/bin:/bin"}
}

// Policy says what happens to a call. A tool denied in the configuration stays
// denied whatever the commands say; anything unknown is asked.
func (r *Registry) Policy(server, tool string) config.Policy {
	c, configured := r.cfg.MCP[server]
	if configured && c.Policy(tool) == config.Deny {
		return config.Deny
	}
	r.mu.Lock()
	s, err := r.load()
	r.mu.Unlock()
	if err != nil {
		return config.Deny
	}
	switch s.Policies[server][tool] {
	case "allow":
		return config.Allow
	case "ask":
		return config.Ask
	case "deny":
		return config.Deny
	}
	if configured {
		return c.Policy(tool)
	}
	return config.Ask
}

// public lists the tools of a server that are open to everyone: what was last
// set by a command, else what the configuration says.
func (r *Registry) public(s *state, server string) []string {
	if tools, set := s.Public[server]; set {
		return tools
	}
	return r.cfg.MCP[server].PublicTools
}

// OpenToAll reports whether a tool may be used outside an owner's direct
// messages: it was opened explicitly and its policy lets it run without asking.
func (r *Registry) OpenToAll(server, tool string) bool {
	r.mu.Lock()
	s, err := r.load()
	r.mu.Unlock()
	return err == nil && slices.Contains(r.public(&s, server), tool) && r.Policy(server, tool) == config.Allow
}

// SetPublic opens tools to everyone. They then run without asking, since a
// stranger could only approve their own request.
func (r *Registry) SetPublic(server string, tools []string) error {
	if len(tools) == 0 {
		return errors.New("name the tools to open")
	}
	if c, ok := r.cfg.MCP[server]; ok {
		for _, tool := range tools {
			if c.Policy(tool) == config.Deny {
				return fmt.Errorf("%s is denied in the configuration file and cannot be opened here", tool)
			}
		}
	}
	return r.change(func(s *state) error {
		if !r.exists(s, server) {
			return fmt.Errorf("there is no server %s", server)
		}
		open := slices.Clone(r.public(s, server))
		if s.Policies[server] == nil {
			s.Policies[server] = map[string]string{}
		}
		for _, tool := range tools {
			if !slices.Contains(open, tool) {
				open = append(open, tool)
			}
			s.Policies[server][tool] = "allow"
		}
		s.Public[server] = open
		return nil
	})
}

// SetPrivate closes tools to everyone but the owners; without tools, all of them.
func (r *Registry) SetPrivate(server string, tools []string) error {
	return r.change(func(s *state) error {
		if !r.exists(s, server) {
			return fmt.Errorf("there is no server %s", server)
		}
		open := []string{}
		if len(tools) > 0 {
			open = slices.DeleteFunc(slices.Clone(r.public(s, server)), func(t string) bool { return slices.Contains(tools, t) })
		}
		s.Public[server] = open
		return nil
	})
}

func (r *Registry) exists(s *state, name string) bool {
	_, c := r.cfg.MCP[name]
	_, i := s.Installed[name]
	return c || i
}

// SetPolicy overrides the policy of one tool.
func (r *Registry) SetPolicy(server, tool, policy string) error {
	if policy != "allow" && policy != "ask" && policy != "deny" {
		return errors.New("the policy must be allow, ask or deny")
	}
	if c, ok := r.cfg.MCP[server]; ok && c.Policy(tool) == config.Deny && policy != "deny" {
		return fmt.Errorf("%s is denied in the configuration file and cannot be opened here", tool)
	}
	return r.change(func(s *state) error {
		if !r.exists(s, server) {
			return fmt.Errorf("there is no server %s", server)
		}
		if s.Policies[server] == nil {
			s.Policies[server] = map[string]string{}
		}
		s.Policies[server][tool] = policy
		return nil
	})
}

// Switch turns a server off or on without removing it.
func (r *Registry) Switch(name string, on bool) error {
	err := r.change(func(s *state) error {
		if !r.exists(s, name) {
			return fmt.Errorf("there is no server %s", name)
		}
		s.Off = slices.DeleteFunc(s.Off, func(n string) bool { return n == name })
		if !on {
			s.Off = append(s.Off, name)
		}
		return nil
	})
	if err == nil && !on {
		r.close(name)
	}
	return err
}

// SetEnv stores a variable (usually a secret) for an installed server.
func (r *Registry) SetEnv(name, key, value string) error {
	if !regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,60}$`).MatchString(key) || blockedEnv(key) {
		return errors.New("that variable name is not allowed")
	}
	return r.change(func(s *state) error {
		i, ok := s.Installed[name]
		if !ok {
			return fmt.Errorf("%s is not an installed server", name)
		}
		if i.Env == nil {
			i.Env = map[string]string{}
		}
		if value == "" {
			delete(i.Env, key)
		} else {
			i.Env[key] = value
		}
		s.Installed[name] = i
		return nil
	})
}

// Variables that would change how the process itself is loaded.
func blockedEnv(key string) bool {
	return key == "PATH" || key == "HOME" || strings.HasPrefix(key, "LD_") || strings.HasPrefix(key, "NODE_") || strings.HasPrefix(key, "NPM_")
}

func (r *Registry) close(name string) {
	r.mu.Lock()
	s := r.running[name]
	delete(r.running, name)
	delete(r.spec, name)
	r.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

// StopIdle stops servers that have not been used and returns their names.
func (r *Registry) StopIdle(idle time.Duration) []string {
	var stopped []string
	for name, s := range r.snapshot() {
		if s.StopIdle(idle) {
			stopped = append(stopped, name)
		}
	}
	return stopped
}

func (r *Registry) CloseAll() {
	for _, s := range r.snapshot() {
		s.Close()
	}
}

func (r *Registry) snapshot() map[string]*Server {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]*Server{}
	for k, v := range r.running {
		out[k] = v
	}
	return out
}
