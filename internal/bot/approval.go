package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

// What cannot be shown in full cannot be approved.
const maxReview = 12_000

type pending struct {
	user, chat int64
	answer     chan bool
}

type approvals struct {
	mu      sync.Mutex
	waiting map[string]pending
}

// ask shows the exact call and waits for the same user to press a button.
// Anything but an explicit yes is a no.
func (b *Bot) ask(ctx context.Context, to telegram.Target, user int64, title string, args json.RawMessage) bool {
	var pretty bytes.Buffer
	if json.Indent(&pretty, args, "", "  ") != nil {
		return false
	}
	if pretty.Len() > maxReview {
		b.say(ctx, to, "That request is too long to review, so it was not run.")
		return false
	}
	id := nonce()
	p := pending{user: user, chat: to.Chat, answer: make(chan bool, 1)}
	b.approvals.mu.Lock()
	b.approvals.waiting[id] = p
	b.approvals.mu.Unlock()
	defer func() {
		b.approvals.mu.Lock()
		delete(b.approvals.waiting, id)
		b.approvals.mu.Unlock()
	}()

	to.ReplyTo = 0
	text := title + "\n\n" + pretty.String()
	msg, err := b.tg.Send(ctx, to, text, telegram.Button{Text: "✅ Allow", Data: "ok:" + id}, telegram.Button{Text: "❌ Deny", Data: "no:" + id})
	if err != nil {
		log.Printf("approval request failed: %v", err)
		return false
	}
	yes, verdict := false, "⏱ Expired, not run"
	select {
	case <-ctx.Done():
	case <-time.After(b.ApprovalTimeout):
	case yes = <-p.answer:
		verdict = "❌ Denied"
		if yes {
			verdict = "✅ Allowed"
		}
	}
	// The buttons sit under the last part of a long request.
	parts := telegram.Split(text, 4000)
	b.tg.Finish(context.WithoutCancel(ctx), to.Chat, msg.ID, parts[len(parts)-1]+"\n\n"+verdict)
	return yes
}

func (b *Bot) onCallback(ctx context.Context, c *telegram.Callback) {
	verb, id, _ := strings.Cut(c.Data, ":")
	b.approvals.mu.Lock()
	p, found := b.approvals.waiting[id]
	// Only the person who asked, in the same chat, may answer.
	valid := found && (verb == "ok" || verb == "no") && c.From.ID == p.user && b.cfg.Allowed(c.From.ID) && c.Message != nil && c.Message.Chat.ID == p.chat
	if valid {
		delete(b.approvals.waiting, id) // one answer only
	}
	b.approvals.mu.Unlock()
	if !valid {
		b.tg.AnswerCallback(ctx, c.ID, "Not valid")
		return
	}
	p.answer <- verb == "ok"
	b.tg.AnswerCallback(ctx, c.ID, "Received")
}
