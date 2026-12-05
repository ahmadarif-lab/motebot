package bot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ahmadarif-lab/motebot/internal/attach"
	"github.com/ahmadarif-lab/motebot/internal/llm"
	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

// Attachments are held in memory only and never written to disk.
const (
	maxRequestFiles = telegram.MaxDownload // bytes of all files in one request
	maxDocumentText = 60_000               // characters taken from the documents of one request
	maxSessionFiles = telegram.MaxDownload // bytes of files one conversation remembers
	maxKeptFiles    = 48 << 20             // bytes of files all conversations remember
)

const readable = "I can read text, photos, and PDF, Word, Excel, PowerPoint and text files."

type album struct {
	messages []*telegram.Message
	more     chan struct{}
}

// gather collects an album, which arrives as one message per file. The first
// call returns all of them once no more arrive; the others return nothing.
func (b *Bot) gather(ctx context.Context, m *telegram.Message) []*telegram.Message {
	if m.MediaGroup == "" {
		return []*telegram.Message{m}
	}
	key := fmt.Sprintf("%d:%d:%s", m.Chat.ID, m.From.ID, m.MediaGroup)
	b.mu.Lock()
	if a := b.albums[key]; a != nil {
		a.messages = append(a.messages, m)
		select {
		case a.more <- struct{}{}:
		default:
		}
		b.mu.Unlock()
		return nil
	}
	a := &album{messages: []*telegram.Message{m}, more: make(chan struct{}, 1)}
	b.albums[key] = a
	b.mu.Unlock()

	for waiting := true; waiting; {
		select {
		case <-a.more:
		case <-time.After(b.AlbumWait):
			waiting = false
		case <-ctx.Done():
			waiting = false
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.albums, key)
	slices.SortFunc(a.messages, func(x, y *telegram.Message) int { return cmp.Compare(x.ID, y.ID) })
	return a.messages
}

// hasMedia reports whether a message carries a photo or a document.
func hasMedia(m *telegram.Message) bool { return len(m.Photo) > 0 || m.Document != nil }

type received struct {
	files     []llm.File
	documents []string // text taken from files, with a heading
	problems  []string // told to the user
	bytes     int
	chars     int
}

// download fetches the attachment of one message into r.
func (b *Bot) download(ctx context.Context, r *received, m *telegram.Message) {
	var id, name string
	var size int64
	switch {
	case m.Document != nil:
		id, name, size = m.Document.FileID, fileName(m.Document.Name), m.Document.Size
	case len(m.Photo) > 0:
		largest := m.Photo[len(m.Photo)-1]
		id, name, size = largest.FileID, "photo-"+strconv.FormatInt(m.ID, 10)+".jpg", largest.Size
	default:
		return
	}
	problem := func(why string) { r.problems = append(r.problems, name+": "+why) }
	left := int64(maxRequestFiles - r.bytes)
	tooLarge := fmt.Sprintf("too large (at most %d MB per message).", maxRequestFiles>>20)
	if size > left {
		problem(tooLarge)
		return
	}
	data, err := b.tg.Download(ctx, id, left)
	if errors.Is(err, telegram.ErrTooLarge) {
		problem(tooLarge)
		return
	}
	if err != nil {
		log.Printf("download: %v", err)
		problem("could not be downloaded.")
		return
	}
	r.bytes += len(data)
	content, err := attach.Read(name, data)
	if err != nil {
		problem("this kind of file cannot be read. " + readable)
		return
	}
	if content.File != nil {
		r.files = append(r.files, *content.File)
		return
	}
	room := maxDocumentText - r.chars
	if room <= 0 {
		problem("left out, the other files already fill the limit.")
		return
	}
	text := truncate(content.Text, room)
	r.chars += len([]rune(text))
	if text != content.Text {
		text += "\n(The rest of the file was cut off.)"
	}
	r.documents = append(r.documents, "<file name=\""+name+"\">\n"+text+"\n</file>")
}

// fileName keeps a sender's file name to a short single line without markup.
func fileName(name string) string {
	name = strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsPrint(c) && !strings.ContainsRune("\"<>", c) {
			return c
		}
		return -1
	}, name))
	if name == "" {
		return "file"
	}
	return truncate(name, 80)
}

func fileBytes(turns [][]llm.Message) (n int) {
	for _, turn := range turns {
		for _, m := range turn {
			for _, f := range m.Files {
				n += len(f.Data)
			}
		}
	}
	return n
}

// forgetFiles drops the oldest remembered files until at most max bytes are
// left. The conversation keeps a note of what was there.
func (s *session) forgetFiles(max int) {
	total := fileBytes(s.turns)
	for _, turn := range s.turns {
		for i := range turn {
			if total <= max {
				return
			}
			m := &turn[i]
			for _, f := range m.Files {
				total -= len(f.Data)
				m.Text += "\n(The attached file " + f.Name + " is no longer available; ask for it again if needed.)"
			}
			m.Files = nil
		}
	}
}

// boundMemory keeps the files remembered by all conversations within bounds,
// forgetting those of the longest unused ones first. The caller holds current.
func (b *Bot) boundMemory(current *session) {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := fileBytes(current.turns)
	var others []*session
	for _, s := range b.sessions {
		if s != current && s.busy.TryLock() {
			defer s.busy.Unlock()
			total += fileBytes(s.turns)
			others = append(others, s)
		}
	}
	slices.SortFunc(others, func(x, y *session) int { return x.last.Compare(y.last) })
	for _, s := range others {
		if total <= maxKeptFiles {
			return
		}
		total -= fileBytes(s.turns)
		s.forgetFiles(0)
	}
}
