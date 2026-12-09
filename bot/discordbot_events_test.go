package bot

import (
	"encoding/json"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// discordgo hands handlers events it couldn't decode (e.g. "unknown component
// type: 20") with the message or interaction left empty; they must be ignored.
func TestHandlersIgnoreUndecodedEvents(t *testing.T) {
	b := &Discord{}
	b.messageCreateHandler(nil, &discordgo.MessageCreate{})
	b.messageCreateHandler(nil, &discordgo.MessageCreate{Message: &discordgo.Message{ID: "1", ChannelID: "c", Content: "https://x.com/a/status/1"}})
	b.interactionCreate(nil, &discordgo.InteractionCreate{})
	if got := b.lastMessage("c"); got != "1" {
		t.Errorf("last message = %q, want 1", got)
	}
}

func TestRecoverHandler(t *testing.T) {
	func() {
		defer recoverHandler("test")
		var m *discordgo.Message
		_ = m.ID
	}()
}

const newComponent = `{"type":20,"id":5,"whatever":{"x":1}}`

func TestDecodeLenientMessageWithUnknownComponent(t *testing.T) {
	raw := []byte(`{"id":"m1","channel_id":"c1","content":"look https://www.tiktok.com/@u/video/1",
		"author":{"id":"u1","username":"someone"},
		"components":[{"type":17,"components":[` + newComponent + `]}]}`)

	var strict discordgo.MessageCreate
	if err := json.Unmarshal(raw, &strict); err == nil {
		t.Fatal("discordgo decodes component type 20 now; decodeLenient may no longer be needed")
	}
	var m discordgo.MessageCreate
	if err := decodeLenient(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "m1" || m.Author == nil || m.Author.ID != "u1" || m.Content == "" {
		t.Errorf("decoded %+v", m.Message)
	}
}

func TestDecodeLenientCommandOnMessageWithUnknownComponent(t *testing.T) {
	raw := []byte(`{"id":"i1","application_id":"a1","type":2,"token":"tok","channel_id":"c1","guild_id":"g1",
		"data":{"id":"cmd","name":"` + previewCommandName + `","type":3,"target_id":"m1",
			"resolved":{"messages":{"m1":{"id":"m1","content":"https://x.com/a/status/1","author":{"id":"u1"},
				"components":[` + newComponent + `]}}}}}`)

	var i discordgo.InteractionCreate
	if err := decodeLenient(raw, &i); err != nil {
		t.Fatal(err)
	}
	if i.Interaction == nil || i.Type != discordgo.InteractionApplicationCommand {
		t.Fatalf("interaction = %+v", i.Interaction)
	}
	data := i.ApplicationCommandData()
	msg := data.Resolved.Messages[data.TargetID]
	if data.Name != previewCommandName || msg == nil || msg.Content != "https://x.com/a/status/1" {
		t.Errorf("data = %+v, msg = %+v", data, msg)
	}
}

func TestDecodeLenientKeepsRealErrors(t *testing.T) {
	var m discordgo.MessageCreate
	if err := decodeLenient([]byte(`{"id":`), &m); err == nil {
		t.Error("want an error for invalid json")
	}
}
