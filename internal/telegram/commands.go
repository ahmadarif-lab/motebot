package telegram

import "context"

// Command is an entry of the menu Telegram shows when a user types "/".
type Command struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// Scope says who sees a list of commands.
type Scope struct {
	Type   string `json:"type"` // default, all_private_chats, all_group_chats, all_chat_administrators, chat
	ChatID int64  `json:"chat_id,omitempty"`
}

func (c *Client) SetCommands(ctx context.Context, scope Scope, commands []Command) error {
	return c.call(ctx, "setMyCommands", map[string]any{"scope": scope, "commands": commands}, nil)
}

func (c *Client) DeleteCommands(ctx context.Context, scope Scope) error {
	return c.call(ctx, "deleteMyCommands", map[string]any{"scope": scope}, nil)
}

// UseCommandMenu makes the button next to the text field open the command list.
func (c *Client) UseCommandMenu(ctx context.Context) error {
	return c.call(ctx, "setChatMenuButton", map[string]any{"menu_button": map[string]string{"type": "commands"}}, nil)
}
