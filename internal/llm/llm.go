// Package llm is the provider-neutral shape of a conversation.
package llm

import (
	"context"
	"encoding/json"
)

type Role string

const (
	User      Role = "user"
	Assistant Role = "assistant"
	Tool      Role = "tool" // the result of a call
)

type Message struct {
	Role   Role
	Text   string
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
