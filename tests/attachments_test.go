package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ahmadarif-lab/motebot/internal/attach"
	"github.com/ahmadarif-lab/motebot/internal/llm"
	"github.com/ahmadarif-lab/motebot/internal/telegram"
)

const jpeg = "\xff\xd8\xff\xe0jpeg-bytes"

func deliver(b harness, chatType string, m telegram.Message) {
	m.From = &telegram.User{ID: owner, FirstName: "U"}
	m.Chat = telegram.Chat{ID: owner, Type: chatType}
	if chatType != "private" {
		m.Chat.ID = -100
	}
	m.Date = time.Now().Unix()
	b.Handle(context.Background(), telegram.Update{Message: &m})
}

func photo(id string) []telegram.Photo {
	return []telegram.Photo{{FileID: "small"}, {FileID: id}}
}

// last returns the newest message of the user in a request to the model.
func last(r llm.Request) llm.Message {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == llm.User {
			return r.Messages[i]
		}
	}
	return llm.Message{}
}

func TestPhotoReachesTheModelAndIsRemembered(t *testing.T) {
	b, tg, model := setup(t, true)
	tg.files["big"] = jpeg
	deliver(b, "private", telegram.Message{ID: 1, Photo: photo("big"), Caption: "what is this?"})
	deliver(b, "private", telegram.Message{ID: 2, Text: "and the colour?"})
	if len(model.requests) != 2 {
		t.Fatalf("requests %d: %s", len(model.requests), tg.texts())
	}
	got := last(model.requests[0])
	if got.Text != "what is this?" || len(got.Files) != 1 || got.Files[0].Type != "image/jpeg" || string(got.Files[0].Data) != jpeg {
		t.Fatalf("%+v", got)
	}
	if earlier := model.requests[1].Messages[0]; len(earlier.Files) != 1 {
		t.Fatalf("the photo was forgotten: %+v", earlier)
	}
}

func TestTextDocumentIsReadByContent(t *testing.T) {
	b, tg, model := setup(t, true)
	tg.files["d"] = "name,total\nbudi,42\n"
	deliver(b, "private", telegram.Message{ID: 1, Document: &telegram.Document{FileID: "d", Name: "a\"><b.csv"}})
	got := last(model.requests[0])
	if !strings.Contains(got.Text, "<file name=\"ab.csv\">") || !strings.Contains(got.Text, "budi,42") || len(got.Files) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestUnreadableAndHugeFilesAreExplained(t *testing.T) {
	b, tg, model := setup(t, true)
	tg.files["bin"] = "\x00\x01\x02"
	deliver(b, "private", telegram.Message{ID: 1, Document: &telegram.Document{FileID: "bin", Name: "x.png"}})
	deliver(b, "private", telegram.Message{ID: 2, Document: &telegram.Document{FileID: "huge", Name: "big.pdf", Size: telegram.MaxDownload + 1}})
	if len(model.requests) != 0 || !strings.Contains(tg.texts(), "x.png: this kind of file cannot be read") || !strings.Contains(tg.texts(), "big.pdf: too large") {
		t.Fatalf("model=%d texts=%s", len(model.requests), tg.texts())
	}
}

func TestAlbumIsOneRequest(t *testing.T) {
	b, tg, model := setup(t, true)
	b.AlbumWait = 300 * time.Millisecond
	tg.files["a"], tg.files["b"] = jpeg+"a", jpeg+"b"
	var wg sync.WaitGroup
	// In a group only the message with the caption mentions the bot.
	wg.Go(func() { deliver(b, "supergroup", telegram.Message{ID: 2, MediaGroup: "g", Photo: photo("b")}) })
	wg.Go(func() {
		deliver(b, "supergroup", telegram.Message{ID: 1, MediaGroup: "g", Photo: photo("a"), Caption: "@Test_bot compare"})
	})
	wg.Wait()
	if len(model.requests) != 1 {
		t.Fatalf("requests %d: %s", len(model.requests), tg.texts())
	}
	if got := last(model.requests[0]); got.Text != "compare" || len(got.Files) != 2 || string(got.Files[0].Data) != jpeg+"a" {
		t.Fatalf("%+v", got)
	}
}

func TestGroupFilesNeedAMentionOrAReply(t *testing.T) {
	b, tg, model := setup(t, true)
	tg.files["a"] = jpeg
	shared := telegram.Message{ID: 1, Photo: photo("a"), Caption: "look"}
	deliver(b, "supergroup", shared)
	if len(model.requests) != 0 || len(tg.all("getFile")) != 0 {
		t.Fatal("a file not addressed to the bot was fetched")
	}
	deliver(b, "supergroup", telegram.Message{ID: 2, Text: "@Test_bot", ReplyTo: &shared})
	if len(model.requests) != 1 {
		t.Fatalf("reply to a photo ignored: %s", tg.texts())
	}
	if got := last(model.requests[0]); len(got.Files) != 1 || !strings.Contains(got.Text, "(Replying to: look)") {
		t.Fatalf("%+v", got)
	}
}

func TestStrangersFilesAreNotFetchedByAPrivateBot(t *testing.T) {
	b, tg, _ := setup(t, false)
	b.Handle(context.Background(), telegram.Update{Message: &telegram.Message{From: &telegram.User{ID: 7}, Chat: telegram.Chat{ID: 7, Type: "private"}, Date: time.Now().Unix(), Photo: photo("a")}})
	if len(tg.all("getFile")) != 0 {
		t.Fatal("fetched")
	}
}

func zipped(files map[string]string) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, text := range files {
		f, _ := w.Create(name)
		f.Write([]byte(text))
	}
	w.Close()
	return buf.Bytes()
}

func TestOfficeDocumentsBecomeText(t *testing.T) {
	for want, files := range map[string]map[string]string{
		"Hello\tworld\nSecond": {"word/document.xml": `<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>Hello</w:t><w:tab/><w:t>world</w:t></w:r></w:p><w:p><w:r><w:t>Second</w:t></w:r></w:p></w:body></w:document>`},
		"--- Sheet 1 ---\nA1=name\tB1=42\tC1=inline": {
			"xl/workbook.xml":          `<workbook/>`,
			"xl/sharedStrings.xml":     `<sst><si><r><t>na</t></r><r><t>me</t></r></si></sst>`,
			"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c r="A1" t="s"><v>0</v></c><c r="B1"><v>42</v></c><c r="C1" t="inlineStr"><is><t>inline</t></is></c></row></sheetData></worksheet>`,
		},
		"--- Slide 1 ---\nTitle\n--- Slide 2 ---\nEnd": {
			"ppt/presentation.xml":  `<p/>`,
			"ppt/slides/slide2.xml": `<s xmlns:a="a"><a:p><a:r><a:t>End</a:t></a:r></a:p></s>`,
			"ppt/slides/slide1.xml": `<s xmlns:a="a"><a:p><a:r><a:t>Title</a:t></a:r></a:p></s>`,
		},
	} {
		got, err := attach.Read("f", zipped(files))
		if err != nil || got.Text != want {
			t.Errorf("%q %v, want %q", got.Text, err, want)
		}
	}
	if _, err := attach.Read("f.docx", zipped(map[string]string{"other": "x"})); !errors.Is(err, attach.ErrUnsupported) {
		t.Errorf("another archive: %v", err)
	}
}
