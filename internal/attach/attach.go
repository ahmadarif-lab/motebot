// Package attach turns a received file into something a model can read. The kind
// is decided by the content, never by the name the sender chose.
package attach

import (
	"bytes"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/ahmadarif-lab/motebot/internal/llm"
)

// ErrUnsupported is returned for content that cannot be read.
var ErrUnsupported = errors.New("unsupported kind of file")

// Content is either a file handed to the model as it is (pictures and PDF), or
// the text taken out of it.
type Content struct {
	File *llm.File
	Text string
}

// Read recognises pictures, PDF, Word, Excel, PowerPoint and plain text files.
func Read(name string, data []byte) (Content, error) {
	file := func(kind string) (Content, error) {
		return Content{File: &llm.File{Name: name, Type: kind, Data: data}}, nil
	}
	switch kind := http.DetectContentType(data); kind {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return file(kind)
	case "application/pdf":
		return file(kind)
	case "application/zip":
		text, err := office(data)
		return Content{Text: text}, err
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(data) == 0 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return Content{}, ErrUnsupported
	}
	return Content{Text: string(data)}, nil
}
