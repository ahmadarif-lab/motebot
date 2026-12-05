// Package telegram is the small part of the Bot API this program uses. Replies
// are always plain text, and files are received into and sent from memory only:
// there is no way to make it upload something from disk.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const messageLimit = 4000

// MaxDownload is the largest file the Bot API lets a bot fetch.
const MaxDownload = 20 << 20

// ErrTooLarge is returned for a file above the size asked for.
var ErrTooLarge = errors.New("the file is too large")

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"` // private, group, supergroup, channel
}

type Message struct {
	ID       int64    `json:"message_id"`
	ThreadID int64    `json:"message_thread_id"`
	IsTopic  bool     `json:"is_topic_message"`
	From     *User    `json:"from"`
	Chat     Chat     `json:"chat"`
	Date     int64    `json:"date"`
	Text     string   `json:"text"`
	Caption  string   `json:"caption"`
	ReplyTo  *Message `json:"reply_to_message"`

	Photo      []Photo   `json:"photo"` // one picture in several sizes, smallest first
	Document   *Document `json:"document"`
	MediaGroup string    `json:"media_group_id"` // shared by the messages of one album
}

type Photo struct {
	FileID string `json:"file_id"`
	Size   int64  `json:"file_size"`
}

type Document struct {
	FileID string `json:"file_id"`
	Name   string `json:"file_name"`
	Size   int64  `json:"file_size"`
}

type Callback struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

type Update struct {
	ID       int64     `json:"update_id"`
	Message  *Message  `json:"message"`
	Callback *Callback `json:"callback_query"`
}

type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type Client struct {
	base, token string
	http        *http.Client
}

func New(token string) *Client { return NewAt("https://api.telegram.org", token) }

// NewAt talks to another server (tests).
func NewAt(base, token string) *Client {
	return &Client{base: base, token: token, http: &http.Client{Timeout: 75 * time.Second}}
}

// hide keeps the token, which is part of every URL, out of errors and logs.
func (c *Client) hide(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(strings.ReplaceAll(err.Error(), c.token, "<token>"))
}

func (c *Client) do(ctx context.Context, method, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, body)
	if err != nil {
		return c.hide(err)
	}
	req.Header.Set("content-type", contentType)
	res, err := c.http.Do(req)
	if err != nil {
		return c.hide(err)
	}
	defer res.Body.Close()
	var reply struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&reply); err != nil {
		return fmt.Errorf("telegram %s: status %d", method, res.StatusCode)
	}
	if !reply.OK {
		return fmt.Errorf("telegram %s: %d %s", method, res.StatusCode, reply.Description)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(reply.Result, out)
}

func (c *Client) call(ctx context.Context, method string, params map[string]any, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.do(ctx, method, "application/json", bytes.NewReader(body), out)
}

func (c *Client) Me(ctx context.Context) (User, error) {
	var u User
	return u, c.call(ctx, "getMe", map[string]any{}, &u)
}

func (c *Client) Updates(ctx context.Context, offset int64) ([]Update, error) {
	var u []Update
	err := c.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 50, "allowed_updates": []string{"message", "callback_query"}}, &u)
	return u, err
}

// Download fetches a file somebody sent, of at most max bytes.
func (c *Client) Download(ctx context.Context, id string, max int64) ([]byte, error) {
	var file struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	if err := c.call(ctx, "getFile", map[string]any{"file_id": id}, &file); err != nil {
		return nil, err
	}
	if file.Size > max {
		return nil, ErrTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/file/bot"+c.token+"/"+file.Path, nil)
	if err != nil {
		return nil, c.hide(err)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.hide(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("telegram download: status %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, c.hide(err)
	}
	if int64(len(data)) > max {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Where a reply goes: the chat, the forum topic and the message answered.
type Target struct {
	Chat, Thread, ReplyTo int64
}

func (t Target) params(p map[string]any) map[string]any {
	p["chat_id"] = t.Chat
	if t.Thread != 0 {
		p["message_thread_id"] = t.Thread
	}
	if t.ReplyTo != 0 {
		p["reply_parameters"] = map[string]any{"message_id": t.ReplyTo, "allow_sending_without_reply": true}
	}
	return p
}

// Send delivers text, split into as many messages as needed. Buttons go under the last.
func (c *Client) Send(ctx context.Context, to Target, text string, buttons ...Button) (Message, error) {
	var last Message
	parts := Split(text, messageLimit)
	for i, part := range parts {
		p := to.params(map[string]any{"text": part, "link_preview_options": map[string]any{"is_disabled": true}})
		if i == len(parts)-1 && len(buttons) > 0 {
			p["reply_markup"] = map[string]any{"inline_keyboard": [][]Button{buttons}}
		}
		if err := c.call(ctx, "sendMessage", p, &last); err != nil {
			return last, err
		}
		to.ReplyTo = 0
	}
	return last, nil
}

// SendPhoto uploads image bytes held in memory.
func (c *Client) SendPhoto(ctx context.Context, to Target, name string, image []byte) error {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	w.WriteField("chat_id", strconv.FormatInt(to.Chat, 10))
	if to.Thread != 0 {
		w.WriteField("message_thread_id", strconv.FormatInt(to.Thread, 10))
	}
	part, err := w.CreateFormFile("photo", name)
	if err != nil {
		return err
	}
	part.Write(image)
	if err := w.Close(); err != nil {
		return err
	}
	return c.do(ctx, "sendPhoto", w.FormDataContentType(), &buf, nil)
}

func (c *Client) Action(ctx context.Context, to Target, action string) {
	to.ReplyTo = 0
	c.call(ctx, "sendChatAction", to.params(map[string]any{"action": action}), nil)
}

func (c *Client) AnswerCallback(ctx context.Context, id, text string) {
	c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text}, nil)
}

// Finish replaces a message's text and removes its buttons.
func (c *Client) Finish(ctx context.Context, chat, message int64, text string) {
	c.call(ctx, "editMessageText", map[string]any{"chat_id": chat, "message_id": message, "text": Split(text, messageLimit)[0]}, nil)
}

// Split cuts text into pieces of at most n bytes, preferring line breaks.
func Split(text string, n int) []string {
	var out []string
	for len(text) > n {
		cut := strings.LastIndexByte(text[:n], '\n')
		if cut < n/2 {
			cut = n
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
		}
		out = append(out, text[:cut])
		text = strings.TrimPrefix(text[cut:], "\n")
	}
	return append(out, text)
}
