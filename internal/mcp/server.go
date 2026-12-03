// Package mcp runs Model Context Protocol servers over stdio, only while they
// are needed.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const maxResult = 24_000 // bytes of a tool result handed to the model

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type Options struct {
	Name, Command string
	Args          []string
	Env           []string // the complete environment of the process
	CacheDir      string   // remembers the tool list between starts
}

type response struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{}

	mu      sync.Mutex
	pending map[int64]chan response
}

type Server struct {
	o Options

	mu       sync.Mutex // guards everything below
	proc     *process
	nextID   int64
	busy     int
	lastUsed time.Time
}

func New(o Options) *Server { return &Server{o: o} }

func (s *Server) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proc != nil
}

// Tools lists what the server offers, from the cache when possible.
func (s *Server) Tools(ctx context.Context) ([]Tool, error) {
	if tools, ok := s.Cached(); ok {
		return tools, nil
	}
	var tools []Tool
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := s.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var reply struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			return nil, err
		}
		tools = append(tools, reply.Tools...)
		if cursor = reply.NextCursor; cursor == "" {
			break
		}
	}
	if raw, err := json.Marshal(tools); err == nil {
		os.WriteFile(s.cache(), raw, 0o600)
	}
	return tools, nil
}

func (s *Server) cache() string {
	return filepath.Join(s.o.CacheDir, "mcp-"+s.o.Name+".tools.json")
}

// Cached returns the tool list without starting the server.
func (s *Server) Cached() ([]Tool, bool) {
	raw, err := os.ReadFile(s.cache())
	var tools []Tool
	return tools, err == nil && json.Unmarshal(raw, &tools) == nil && len(tools) > 0
}

// Call runs a tool and returns its text output.
func (s *Server) Call(ctx context.Context, tool string, arguments json.RawMessage) (string, error) {
	raw, err := s.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": arguments})
	if err != nil {
		return "", err
	}
	var reply struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return "", err
	}
	var out []string
	for _, c := range reply.Content {
		if c.Type == "text" {
			out = append(out, c.Text)
		} else {
			out = append(out, "["+c.Type+" not shown]")
		}
	}
	text := strings.Join(out, "\n")
	if len(text) > maxResult {
		text = strings.ToValidUTF8(text[:maxResult], "") + "\n[truncated]"
	}
	if reply.IsError {
		return "The tool reported an error: " + text, nil
	}
	return text, nil
}

func (s *Server) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	s.busy++
	proc, err := s.proc, error(nil)
	if proc != nil {
		select {
		case <-proc.done:
			proc, s.proc = nil, nil
		default:
		}
	}
	if proc == nil {
		proc, err = s.start(ctx)
		s.proc = proc
	}
	s.nextID++
	id := s.nextID
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.lastUsed = time.Now()
		s.mu.Unlock()
	}()
	if err != nil {
		return nil, fmt.Errorf("starting %s: %w", s.o.Name, err)
	}
	return proc.request(ctx, id, method, params)
}

// start launches the process and completes the handshake. s.mu is held.
func (s *Server) start(ctx context.Context) (*process, error) {
	cmd := exec.Command(s.o.Command, s.o.Args...)
	cmd.Env = s.o.Env
	cmd.Dir = s.o.CacheDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, stdin: stdin, done: make(chan struct{}), pending: map[int64]chan response{}}
	go p.read(stdout)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	s.nextID++
	if _, err := p.request(ctx, s.nextID, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "motebot", "version": "1.0"},
	}); err != nil {
		p.stop()
		return nil, err
	}
	if err := p.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		p.stop()
		return nil, err
	}
	return p, nil
}

func (p *process) write(message any) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err = p.stdin.Write(append(raw, '\n'))
	return err
}

func (p *process) request(ctx context.Context, id int64, method string, params any) (json.RawMessage, error) {
	ch := make(chan response, 1)
	p.mu.Lock()
	p.pending[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
	}()
	if err := p.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("the MCP server stopped")
	case r := <-ch:
		if r.Error != nil {
			return nil, errors.New(r.Error.Message)
		}
		return r.Result, nil
	}
}

func (p *process) read(stdout io.Reader) {
	defer func() {
		p.cmd.Wait()
		close(p.done)
	}()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), 32<<20)
	for scanner.Scan() {
		var m struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
			response
		}
		if json.Unmarshal(scanner.Bytes(), &m) != nil || m.ID == nil {
			continue // notifications and stray output
		}
		if m.Method != "" { // a request from the server: nothing is offered to it
			p.write(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "error": map[string]any{"code": -32601, "message": "not supported"}})
			continue
		}
		p.mu.Lock()
		ch := p.pending[*m.ID]
		p.mu.Unlock()
		if ch != nil {
			ch <- m.response
		}
	}
}

func (p *process) stop() {
	p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-p.done
	}
}

// StopIdle ends the process if it has not been used for the given time.
func (s *Server) StopIdle(idle time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil || s.busy > 0 || time.Since(s.lastUsed) < idle {
		return false
	}
	s.proc.stop()
	s.proc = nil
	return true
}

func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != nil {
		s.proc.stop()
		s.proc = nil
	}
}
