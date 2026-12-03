package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/config"
)

// Only packages of the npm registry: no URLs, paths or git references.
var packageSpec = regexp.MustCompile(`^((?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*)(?:@([0-9A-Za-z][0-9A-Za-z.+-]*))?$`)

// Candidate is a package that has been looked up but not installed.
type Candidate struct {
	Server      string `json:"server"`
	Package     string `json:"package"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Publisher   string `json:"publisher"`
	Published   string `json:"published"`
	Repository  string `json:"repository"`
}

func (r *Registry) npm(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	npm := filepath.Join(r.cfg.NodeDir, "npm")
	cmd := exec.CommandContext(ctx, npm, args...)
	cmd.Env = r.env(npm)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			lines := strings.Split(strings.TrimSpace(string(exit.Stderr)), "\n")
			return nil, fmt.Errorf("npm: %s", strings.Join(lines[:min(len(lines), 3)], " "))
		}
		return nil, err
	}
	return out, nil
}

// Lookup resolves what would be installed, down to the exact version.
func (r *Registry) Lookup(ctx context.Context, spec, name string) (Candidate, error) {
	var c Candidate
	if r.cfg.Public {
		return c, errors.New("a public bot cannot install MCP servers")
	}
	m := packageSpec.FindStringSubmatch(spec)
	if m == nil {
		return c, errors.New("give an npm package name, for example @scope/name or name@1.2.3")
	}
	if name == "" {
		name = strings.Map(func(x rune) rune {
			if x >= 'a' && x <= 'z' || x >= '0' && x <= '9' {
				return x
			}
			return -1
		}, strings.TrimSuffix(strings.TrimSuffix(m[1][strings.LastIndex(m[1], "/")+1:], "-server"), "-mcp"))
		name = name[:min(len(name), 20)]
	}
	if !config.ServerName.MatchString(name) {
		return c, errors.New("a server name uses lowercase letters and digits, at most 20")
	}
	for _, e := range r.List() {
		if e.Name == name {
			return c, fmt.Errorf("server %s already exists", name)
		}
	}
	raw, err := r.npm(ctx, r.cfg.StateDir, "view", spec, "name", "version", "description", "_npmUser.name", "time", "repository.url", "--json")
	if err != nil {
		return c, err
	}
	if len(raw) > 0 && raw[0] == '[' { // a range matched several versions: take the newest
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			return c, errors.New("package not found")
		}
		raw = list[len(list)-1]
	}
	var v struct {
		Name        string            `json:"name"`
		Version     string            `json:"version"`
		Description string            `json:"description"`
		Publisher   string            `json:"_npmUser.name"`
		Time        map[string]string `json:"time"`
		Repository  string            `json:"repository.url"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Name != m[1] || v.Version == "" {
		return c, errors.New("package not found")
	}
	return Candidate{name, v.Name, v.Version, v.Description, v.Publisher, v.Time[v.Version], v.Repository}, nil
}

// Install fetches the looked-up version without running its install scripts and
// checks that it answers as an MCP server.
func (r *Registry) Install(ctx context.Context, c Candidate) ([]Tool, error) {
	if r.cfg.Public || !config.ServerName.MatchString(c.Server) || !packageSpec.MatchString(c.Package+"@"+c.Version) {
		return nil, errors.New("invalid install request")
	}
	dir := filepath.Join(r.cfg.StateDir, "mcp-packages", c.Server)
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tools, err := r.install(ctx, c, dir)
	if err != nil {
		r.close(c.Server)
		r.change(func(s *state) error { delete(s.Installed, c.Server); return nil })
		os.RemoveAll(dir)
	}
	return tools, err
}

func (r *Registry) install(ctx context.Context, c Candidate, dir string) ([]Tool, error) {
	if _, err := r.npm(ctx, dir, "install", "--prefix", dir, "--ignore-scripts", "--omit=dev", "--no-audit", "--no-fund", "--save-exact", c.Package+"@"+c.Version); err != nil {
		return nil, err
	}
	root := filepath.Join(dir, "node_modules", filepath.FromSlash(c.Package))
	raw, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Bin json.RawMessage `json:"bin"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	entry, one := "", ""
	var several map[string]string
	switch {
	case json.Unmarshal(manifest.Bin, &one) == nil:
		entry = one
	case json.Unmarshal(manifest.Bin, &several) == nil && len(several) > 0:
		keys := make([]string, 0, len(several))
		for k := range several {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		entry = several[keys[0]]
		if v, ok := several[c.Package[strings.LastIndex(c.Package, "/")+1:]]; ok {
			entry = v
		}
	}
	path := filepath.Join(root, filepath.FromSlash(entry))
	if entry == "" || !strings.HasPrefix(path, root+string(filepath.Separator)) {
		return nil, errors.New("the package has no program to run")
	}
	err = r.change(func(s *state) error {
		s.Installed[c.Server] = Installed{Package: c.Package + "@" + c.Version, Command: filepath.Join(r.cfg.NodeDir, "node"), Args: []string{path}}
		delete(s.Policies, c.Server) // a new server starts with everything asked
		s.Off = slices.DeleteFunc(s.Off, func(n string) bool { return n == c.Server })
		return nil
	})
	if err != nil {
		return nil, err
	}
	server := r.Server(c.Server)
	if server == nil {
		return nil, errors.New("the server could not be prepared")
	}
	os.Remove(server.cache())
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	tools, err := server.Tools(ctx)
	if err != nil {
		// Many servers refuse to start before their keys are set: keep it.
		return nil, nil
	}
	return tools, nil
}

// Remove deletes an installed server and its files. Configured ones can only be
// switched off.
func (r *Registry) Remove(name string) error {
	if _, ok := r.cfg.MCP[name]; ok {
		return fmt.Errorf("%s comes from the configuration file; switch it off instead", name)
	}
	r.close(name)
	err := r.change(func(s *state) error {
		if _, ok := s.Installed[name]; !ok {
			return fmt.Errorf("there is no server %s", name)
		}
		delete(s.Installed, name)
		delete(s.Policies, name)
		s.Off = slices.DeleteFunc(s.Off, func(n string) bool { return n == name })
		return nil
	})
	if err != nil {
		return err
	}
	os.Remove(filepath.Join(r.cfg.StateDir, "mcp-"+name+".tools.json"))
	return os.RemoveAll(filepath.Join(r.cfg.StateDir, "mcp-packages", name))
}
