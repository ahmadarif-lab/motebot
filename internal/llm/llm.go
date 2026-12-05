// Package llm is the provider-neutral shape of a conversation.
package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
)

type Role string

const (
	User      Role = "user"
	Assistant Role = "assistant"
	Tool      Role = "tool" // the result of a call
)

// File is a picture or a PDF the model reads itself.
type File struct {
	Name, Type string // Type is the media type, such as image/jpeg
	Data       []byte
}

// IsImage reports whether the file is a picture.
func (f File) IsImage() bool { return strings.HasPrefix(f.Type, "image/") }

// DataURL is the file as providers take it inside a request.
func (f File) DataURL() string {
	return "data:" + f.Type + ";base64," + base64.StdEncoding.EncodeToString(f.Data)
}

type Message struct {
	Role   Role
	Text   string
	Files  []File // for User
	CallID string // for Tool: which call this answers

	// Native holds the provider's own form of an assistant turn. It is sent back
	// unchanged, which providers require to continue their reasoning.
	Native []json.RawMessage
}

// Function is a tool the model may call.
type Function struct {
	Name, Description string
	Parameters        json.RawMessage
}

type Call struct {
	ID, Name, Arguments string
}

type Request struct {
	Instructions string
	Messages     []Message
	Tools        []Function
}

type Reply struct {
	Text    string
	Calls   []Call
	Message Message // append it to the conversation
}

type Model interface {
	Respond(ctx context.Context, r Request) (Reply, error)
}
