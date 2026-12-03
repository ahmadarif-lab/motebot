package tests

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCommandMenuIsPublished(t *testing.T) {
	b, tg, _ := setup(t, false)
	b.PublishCommands(context.Background())
	var deleted, set []string
	for _, c := range tg.all("deleteMyCommands") {
		deleted = append(deleted, c.raw)
	}
	for _, c := range tg.all("setMyCommands") {
		raw, _ := json.Marshal(c.body)
		set = append(set, string(raw))
	}
	if len(deleted) != 3 || len(set) != 2 {
		t.Fatalf("deleted %v set %v", deleted, set)
	}
	if strings.Contains(set[0], `"mcp"`) || !strings.Contains(set[0], `"default"`) {
		t.Fatalf("everyone's menu: %s", set[0])
	}
	if !strings.Contains(set[1], `"mcp"`) || !strings.Contains(set[1], `"chat_id":42`) {
		t.Fatalf("owner's menu: %s", set[1])
	}

	say(b, owner, "private", "/help")
	say(b, owner, "supergroup", "/help@Test_bot")
	texts := strings.Split(tg.texts(), "\n---\n")
	if !strings.Contains(texts[0], "/mcp") || strings.Contains(texts[1], "/mcp") {
		t.Fatalf("help: %v", texts)
	}
}
