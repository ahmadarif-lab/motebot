// Package bot decides who is answered, with which abilities.
//
// The rules that keep the bot safe are enforced here, not left to the model:
//   - MCP tools exist in the direct messages of an owner; anyone else, and any
//     group, only gets the tools an owner opened explicitly;
//   - a tool that is not explicitly allowed needs the owner's approval per call;
//   - only an owner, typing a command, can install servers or open tools;
//   - nothing the model writes can make a file on this machine be read or sent.
package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/chat"
	"github.com/ahmadarif-lab/motebot/internal/codex"
	"github.com/ahmadarif-lab/motebot/internal/config"
	"github.com/ahmadarif-lab/motebot/internal/llm"
	"github.com/ahmadarif-lab/motebot/internal/mcp"
	"github.com/ahmadarif-lab/motebot/internal/search"
	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

const (
	staleAfter  = 5 * time.Minute // older messages (sent while down) are ignored
	maxInput    = 4000            // characters of one message
	maxHistory  = 10              // exchanges remembered per conversation
	concurrency = 4
)

type Imager interface {
	Image(ctx context.Context, prompt string) ([]byte, string, error)
}

type Searcher interface {
	Search(ctx context.Context, query string) (string, error)
}

type Bot struct {
	cfg    *config.Config
	tg     *telegram.Client
	model  llm.Model
	images Imager // nil: no image generation
	search Searcher

	prompt, privatePrompt string
	mcp                   *mcp.Registry

	// ApprovalTimeout is how long an approval request waits; no answer means no.
	ApprovalTimeout time.Duration
	// AlbumWait is how long to wait for the next file of an album.
	AlbumWait time.Duration

	me        telegram.User
	limits    *limiter
	approvals approvals
	slots     chan struct{}

	mu       sync.Mutex
	sessions map[string]*session
	albums   map[string]*album
}

type session struct {
	busy sync.Mutex // one message at a time per conversation

	turns  [][]llm.Message
	loaded map[string]bool // MCP servers whose tools this conversation uses
	last   time.Time
}

// New builds a bot that talks to the real services.
func New(cfg *config.Config, auth *codex.Auth) (*Bot, error) {
	if cfg.TelegramToken == "" {
		return nil, errors.New("TELEGRAM_BOT_TOKEN is not set")
	}
	if cfg.Search && cfg.BraveKey == "" {
		return nil, errors.New("web search is on but BRAVE_API_KEY is not set")
	}
	if (cfg.Provider == "codex" || cfg.Images) && !auth.SignedIn() {
		return nil, errors.New("this bot needs a ChatGPT sign-in: run the login command (or turn images off)")
	}
	subscription := codex.NewClient(auth, cfg.Model, cfg.Effort)
	var model llm.Model = subscription
	if cfg.Provider != "codex" {
		if cfg.APIKey == "" {
			return nil, fmt.Errorf("%s is not set", config.Providers[cfg.Provider].KeyEnv)
		}
		model = chat.New(chat.Flavor(cfg.Provider), cfg.BaseURL, cfg.APIKey, cfg.Model, cfg.Effort)
	}
	var images Imager
	if cfg.Images {
		images = subscription
	}
	return NewWith(cfg, telegram.New(cfg.TelegramToken), model, images, search.New(cfg.BraveKey))
}

// NewWith builds a bot on the given services (tests).
func NewWith(cfg *config.Config, tg *telegram.Client, model llm.Model, images Imager, searcher Searcher) (*Bot, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	b := &Bot{
		cfg: cfg, tg: tg, model: model, images: images, search: searcher,
		mcp: mcp.NewRegistry(cfg), limits: newLimiter(), sessions: map[string]*session{},
		approvals: approvals{waiting: map[string]pending{}}, ApprovalTimeout: 5 * time.Minute,
		slots: make(chan struct{}, concurrency), albums: map[string]*album{}, AlbumWait: 1500 * time.Millisecond,
	}
	var err error
	if b.prompt, err = read(cfg.PromptFiles); err != nil {
		return nil, err
	}
	if b.privatePrompt, err = read(cfg.PrivatePromptFiles); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, err
	}
	return b, nil
}

func read(files []string) (string, error) {
	var out []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("prompt file: %w", err)
		}
		out = append(out, strings.TrimSpace(string(raw)))
	}
	return strings.Join(out, "\n\n"), nil
}

// Identify asks Telegram who the bot is; needed to recognise mentions.
func (b *Bot) Identify(ctx context.Context) error {
	me, err := b.tg.Me(ctx)
	if err == nil {
		b.me = me
	}
	return err
}

// Servers gives access to the bot's MCP servers.
func (b *Bot) Servers() *mcp.Registry { return b.mcp }

// Run receives updates until the context ends.
func (b *Bot) Run(ctx context.Context) error {
	if err := b.Identify(ctx); err != nil {
		return err
	}
	me := b.me
	log.Printf("%s: running as @%s (public=%v, MCP servers=%d)", b.cfg.Name, me.Username, b.cfg.Public, len(b.mcp.List()))
	b.PublishCommands(ctx)
	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		b.mcp.CloseAll()
	}()
	go b.housekeeping(ctx)

	var offset int64
	for ctx.Err() == nil {
		updates, err := b.tg.Updates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			log.Printf("getUpdates: %v", err)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			continue
		}
		for _, u := range updates {
			offset = u.ID + 1
			wg.Go(func() { b.Handle(ctx, u) })
		}
	}
	return nil
}

func (b *Bot) housekeeping(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, name := range b.mcp.StopIdle(time.Duration(b.cfg.MCPIdleMinutes) * time.Minute) {
			log.Printf("mcp %s: stopped after being idle", name)
		}
		ttl := 12 * time.Hour
		if b.cfg.Public {
			ttl = time.Hour
		}
		b.mu.Lock()
		for key, s := range b.sessions {
			if s.busy.TryLock() {
				if time.Since(s.last) > ttl {
					delete(b.sessions, key)
				}
				s.busy.Unlock()
			}
		}
		b.mu.Unlock()
	}
}

// Handle processes one update.
func (b *Bot) Handle(ctx context.Context, u telegram.Update) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic while handling an update: %v", r)
		}
	}()
	switch {
	case u.Callback != nil:
		b.onCallback(ctx, u.Callback)
	case u.Message != nil:
		b.onMessage(ctx, u.Message)
	}
}

type request struct {
	to      telegram.Target
	from    telegram.User
	text    string
	quoted  string
	files   []llm.File // pictures and PDF of this message and the one replied to
	docs    []string   // text of other attached files
	group   bool
	private bool // a direct message of an owner
}

func (b *Bot) onMessage(ctx context.Context, m *telegram.Message) {
	if m.From == nil || m.From.IsBot || time.Since(time.Unix(m.Date, 0)) > staleAfter {
		return
	}
	direct := m.Chat.Type == "private"
	group := m.Chat.Type == "group" || m.Chat.Type == "supergroup"
	if !direct && !group {
		return
	}
	messages := b.gather(ctx, m)
	if messages == nil {
		return // part of an album that another call handles
	}
	// An album has its caption on one of its messages.
	m = messages[0]
	if i := slices.IndexFunc(messages, func(x *telegram.Message) bool { return x.Caption != "" }); i >= 0 {
		m = messages[i]
	}
	text := said(m)
	mention := "@" + b.me.Username
	mentioned := containsMention(text, mention)
	repliedTo := m.ReplyTo != nil && m.ReplyTo.From != nil && m.ReplyTo.From.ID == b.me.ID
	command, target := parseCommand(text)
	if target != "" && !strings.EqualFold(target, b.me.Username) {
		return // a command for another bot
	}
	if group && !mentioned && !repliedTo && target == "" {
		return // not addressed to this bot: ignored and not remembered
	}

	to := telegram.Target{Chat: m.Chat.ID}
	if m.IsTopic {
		to.Thread = m.ThreadID
	}
	if group {
		to.ReplyTo = m.ID
	}
	user := strconv.FormatInt(m.From.ID, 10)
	owner := b.cfg.Allowed(m.From.ID)
	if !b.cfg.Public && !owner {
		if direct && b.limits.take(quota{"stranger:" + user, 1}) {
			b.say(ctx, to, "This is a private bot.")
		}
		return
	}

	key := strconv.FormatInt(to.Chat, 10) + ":" + strconv.FormatInt(to.Thread, 10) + ":" + user
	switch command {
	case "":
	case "start", "help":
		b.say(ctx, to, b.help(owner && direct))
		return
	case "mcp":
		// Typed by a person and handled here: the model has no way to reach these.
		if b.cfg.MCPChatCommands && direct && owner {
			b.mcpCommand(ctx, to, m.From.ID, strings.Fields(text)[1:])
		}
		return
	case "reset":
		b.mu.Lock()
		delete(b.sessions, key)
		b.mu.Unlock()
		b.say(ctx, to, "Conversation reset.")
		return
	default:
		if direct {
			b.say(ctx, to, "Unknown command. Try /help.")
		}
		return
	}
	text = strings.TrimSpace(removeMention(text, mention))
	attached := slices.ContainsFunc(messages, hasMedia)
	// Mentioning the bot in a reply to a file is a question about that file.
	if text == "" && !attached && (m.ReplyTo == nil || !hasMedia(m.ReplyTo)) {
		if direct {
			b.say(ctx, to, readable)
		}
		return
	}
	// The owners of a public bot are not held to the limits meant for strangers.
	unlimited := b.cfg.Public && owner
	if !unlimited && !b.limits.take(quota{"msg:" + user, b.cfg.Limits.MessagesPerUserHour}, quota{"msg", b.cfg.Limits.MessagesPerHour}) {
		if b.limits.take(quota{"warned:" + user, 1}) {
			b.say(ctx, to, "You reached the hourly message limit. Please try again later.")
		}
		return
	}

	req := request{to: to, from: *m.From, text: truncate(text, maxInput), group: group, private: direct && owner}
	if m.ReplyTo != nil {
		req.quoted = truncate(said(m.ReplyTo), 1500)
	}
	s := b.session(key)
	if !s.busy.TryLock() {
		b.say(ctx, to, "One moment, I am still working on your previous message.")
		return
	}
	defer s.busy.Unlock()
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	case <-ctx.Done():
		return
	}
	s.last = time.Now()

	var got received
	if attached || (m.ReplyTo != nil && hasMedia(m.ReplyTo)) {
		b.tg.Action(ctx, to, "typing")
		for _, part := range messages {
			b.download(ctx, &got, part)
		}
		if len(got.problems) > 0 {
			b.say(ctx, to, strings.Join(got.problems, "\n"))
			if req.text == "" && len(got.files)+len(got.documents) == 0 {
				return
			}
		}
		if m.ReplyTo != nil {
			b.download(ctx, &got, m.ReplyTo)
		}
	}
	req.files, req.docs = got.files, got.documents
	if len(got.problems) > 0 {
		req.docs = append(req.docs, "(Files that could not be read: "+strings.Join(got.problems, " ")+")")
	}
	if err := b.converse(ctx, s, req); err != nil && ctx.Err() == nil {
		log.Printf("conversation failed: %v", err)
		if len(req.files) > 0 {
			b.say(ctx, to, "Sorry, that did not work. The configured model may not be able to read this attachment; please try again or send it another way.")
		} else {
			b.say(ctx, to, "Sorry, something went wrong. Please try again shortly.")
		}
	}
	b.boundMemory(s)
}

// said is what a message says: its text, or the caption of its file.
func said(m *telegram.Message) string {
	if m.Text != "" {
		return m.Text
	}
	return m.Caption
}

func (b *Bot) session(key string) *session {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[key]
	if s == nil {
		s = &session{loaded: map[string]bool{}, last: time.Now()}
		b.sessions[key] = s
	}
	return s
}

func (b *Bot) say(ctx context.Context, to telegram.Target, text string) {
	if _, err := b.tg.Send(ctx, to, text); err != nil {
		log.Printf("send: %v", err)
	}
}

// parseCommand reads "/name" or "/name@bot" at the start of a message.
func parseCommand(text string) (name, target string) {
	if !strings.HasPrefix(text, "/") {
		return "", ""
	}
	word := strings.Fields(text)[0][1:]
	name, target, _ = strings.Cut(word, "@")
	for _, r := range name {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return "", "" // a path or other text, not a command
		}
	}
	return name, target
}

func isNameByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func mentionAt(text, mention string) int {
	lower, want := strings.ToLower(text), strings.ToLower(mention)
	if len(lower) != len(text) {
		return strings.Index(text, mention)
	}
	for from := 0; ; {
		i := strings.Index(lower[from:], want)
		if i < 0 {
			return -1
		}
		i += from
		if end := i + len(want); end == len(text) || !isNameByte(text[end]) {
			return i
		}
		from = i + 1
	}
}

func containsMention(text, mention string) bool {
	return len(mention) > 1 && mentionAt(text, mention) >= 0
}

func removeMention(text, mention string) string {
	for containsMention(text, mention) {
		i := mentionAt(text, mention)
		text = text[:i] + text[i+len(mention):]
	}
	return text
}

func truncate(s string, max int) string {
	n := 0
	for i := range s {
		if n++; n > max {
			return s[:i] + "…"
		}
	}
	return s
}

func nonce() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
