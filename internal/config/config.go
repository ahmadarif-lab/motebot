// Package config loads one bot's settings. Secrets come from the environment.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Policy decides what happens when the model wants to use an MCP tool.
type Policy int

const (
	Ask   Policy = iota // the user approves each call with a button (default)
	Allow               // runs without asking
	Deny                // never offered to the model, never run
)

// ProviderInfo describes a supported model provider.
type ProviderInfo struct {
	BaseURL, Model, KeyEnv string
}

// Providers lists them. "codex" signs in with a ChatGPT account; the others use
// an API key. "openai" is any other Chat Completions compatible service.
var Providers = map[string]ProviderInfo{
	"codex":    {Model: "gpt-5.6-luna"},
	"deepseek": {BaseURL: "https://api.deepseek.com", Model: "deepseek-flash", KeyEnv: "DEEPSEEK_API_KEY"},
	"zai":      {BaseURL: "https://api.z.ai/api/paas/v4", Model: "glm-5.4", KeyEnv: "ZAI_API_KEY"},
	"openai":   {BaseURL: "https://api.openai.com/v1", KeyEnv: "OPENAI_API_KEY"},
}

type Server struct {
	Description string   `json:"description"`
	Command     string   `json:"command"`
	Args        []string `json:"args,omitempty"`
	PassEnv     []string `json:"pass_env,omitempty"` // only these variables reach the server
	Allow       []string `json:"allow,omitempty"`
	Deny        []string `json:"deny,omitempty"`

	// PublicTools are open to everyone the bot talks to, also in groups. All
	// other tools exist only in the direct messages of an owner.
	PublicTools []string `json:"public_tools,omitempty"`
}

func (s Server) Policy(tool string) Policy {
	switch {
	case slices.Contains(s.Deny, tool):
		return Deny
	case slices.Contains(s.Allow, tool):
		return Allow
	}
	return Ask
}

type Limits struct {
	MessagesPerUserHour int `json:"messages_per_user_hour,omitempty"` // 0 = no limit
	MessagesPerHour     int `json:"messages_per_hour,omitempty"`
	ImagesPerUserHour   int `json:"images_per_user_hour,omitempty"`
	ImagesPerHour       int `json:"images_per_hour,omitempty"`
	// Calls to MCP tools outside the owner's direct messages.
	ToolCallsPerUserHour int `json:"tool_calls_per_user_hour,omitempty"`
	ToolCallsPerHour     int `json:"tool_calls_per_hour,omitempty"`
	ToolRounds           int `json:"tool_rounds,omitempty"`
}

type Config struct {
	Name     string `json:"name"`
	StateDir string `json:"state_dir"`

	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url,omitempty"`
	Effort   string `json:"reasoning_effort,omitempty"`
	Timezone string `json:"timezone,omitempty"`

	// A public bot answers anyone. AllowedUsers are the owners: required for a
	// private bot, optional for a public one (without them nobody manages it
	// from chat and only public tools can be reached).
	Public       bool    `json:"public"`
	AllowedUsers []int64 `json:"allowed_users,omitempty"`

	PromptFiles        []string `json:"prompt_files,omitempty"`         // every chat
	PrivatePromptFiles []string `json:"private_prompt_files,omitempty"` // direct messages of owners only

	Search bool   `json:"search"`
	Images bool   `json:"images"` // needs a ChatGPT sign-in, whatever the provider
	Limits Limits `json:"limits"`

	MCPChatCommands bool              `json:"mcp_chat_commands,omitempty"` // manage servers with /mcp
	MCPIdleMinutes  int               `json:"mcp_idle_minutes,omitempty"`
	NodeDir         string            `json:"node_dir,omitempty"` // where node and npm live, for MCP packages
	MCP             map[string]Server `json:"mcp_servers,omitempty"`

	TelegramToken string `json:"-"`
	BraveKey      string `json:"-"`
	APIKey        string `json:"-"`
}

var (
	BotName    = regexp.MustCompile(`^[a-z0-9]{1,20}$`)
	ServerName = BotName
)

// Parse reads a configuration without checking it.
func Parse(raw []byte) (*Config, error) {
	c := &Config{Provider: "codex"}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields() // a misspelt safety setting must not be ignored
	return c, dec.Decode(c)
}

// Load reads the file, fills defaults, takes secrets from the environment and
// refuses configurations that would be unsafe.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Defaults()
	c.TelegramToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	c.BraveKey = os.Getenv("BRAVE_API_KEY")
	if env := Providers[c.Provider].KeyEnv; env != "" {
		c.APIKey = os.Getenv(env)
	}
	return c, c.Validate()
}

func (c *Config) Defaults() {
	p := Providers[c.Provider]
	if c.Model == "" {
		c.Model = p.Model
	}
	if c.BaseURL == "" {
		c.BaseURL = p.BaseURL
	}
	if c.MCPIdleMinutes <= 0 {
		c.MCPIdleMinutes = 5
	}
	if c.NodeDir == "" {
		c.NodeDir = "/usr/bin"
	}
	if c.Limits.ToolRounds <= 0 {
		c.Limits.ToolRounds = 8
	}
	if c.Public {
		if c.Limits.ToolCallsPerUserHour <= 0 {
			c.Limits.ToolCallsPerUserHour = 20
		}
		if c.Limits.ToolCallsPerHour <= 0 {
			c.Limits.ToolCallsPerHour = 200
		}
	}
}

func (c *Config) Validate() error {
	if !BotName.MatchString(c.Name) || c.StateDir == "" {
		return errors.New("config: name (lowercase letters and digits, at most 20) and state_dir are required")
	}
	if c.Provider != "" {
		if _, known := Providers[c.Provider]; !known {
			return fmt.Errorf("config: unknown provider %q", c.Provider)
		}
		if c.Provider != "codex" && !strings.HasPrefix(c.BaseURL, "https://") && !strings.HasPrefix(c.BaseURL, "http://127.0.0.1") && !strings.HasPrefix(c.BaseURL, "http://localhost") && c.BaseURL != "" {
			return errors.New("config: base_url must use https (or localhost)")
		}
	}
	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return fmt.Errorf("config: %w", err)
		}
	}
	if !c.Public && len(c.AllowedUsers) == 0 {
		return errors.New("config: a private bot needs allowed_users")
	}
	owned := len(c.AllowedUsers) > 0
	if !owned && (c.MCPChatCommands || len(c.PrivatePromptFiles) > 0) {
		return errors.New("config: chat commands and private prompt files need an owner in allowed_users")
	}
	if c.Public && (c.Limits.MessagesPerUserHour <= 0 || c.Limits.MessagesPerHour <= 0 || (c.Images && (c.Limits.ImagesPerUserHour <= 0 || c.Limits.ImagesPerHour <= 0))) {
		return errors.New("config: a public bot needs message and image limits")
	}
	for name, s := range c.MCP {
		if !ServerName.MatchString(name) || s.Command == "" {
			return fmt.Errorf("config: MCP server %q needs a short lowercase name and a command", name)
		}
		if !owned && len(s.PublicTools) == 0 {
			return fmt.Errorf("config: %q has no public tools and the bot has no owner, so nobody could use it", name)
		}
		// Strangers cannot be asked for approval: they would approve themselves.
		for _, tool := range s.PublicTools {
			if s.Policy(tool) != Allow {
				return fmt.Errorf("config: %q: public tool %q must also be in allow", name, tool)
			}
		}
	}
	return nil
}

func (c *Config) Allowed(user int64) bool { return slices.Contains(c.AllowedUsers, user) }

func (c *Config) Location() *time.Location {
	if c.Timezone != "" {
		if l, err := time.LoadLocation(c.Timezone); err == nil {
			return l
		}
	}
	return time.Local
}
