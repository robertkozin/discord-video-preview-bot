package bot

import (
	"encoding/json"
	"fmt"

	"github.com/bwmarrin/discordgo"
)

// rawEvent decodes the events the bot acts on itself instead of taking
// discordgo's typed ones. discordgo (v0.29 and master) fails on component
// types it doesn't know, e.g. "unknown component type: 20", and then hands
// handlers a half-filled struct: no author, or a nil interaction. The bot
// never needs a message's components (the link is in its content), so an
// event that doesn't decode is decoded again without them, and a message or
// a "Video Preview" on one that uses a new component works like any other.
func (b *Discord) rawEvent(s *discordgo.Session, e *discordgo.Event) {
	defer recoverHandler(e.Type)
	switch e.Type {
	case "MESSAGE_CREATE":
		var m discordgo.MessageCreate
		if err := decodeLenient(e.RawData, &m); err != nil {
			fmt.Printf("discord: decoding %s: %v\n", e.Type, err)
			return
		}
		b.messageCreateHandler(s, &m)
	case "INTERACTION_CREATE":
		var i discordgo.InteractionCreate
		if err := decodeLenient(e.RawData, &i); err != nil {
			fmt.Printf("discord: decoding %s: %v\n", e.Type, err)
			return
		}
		b.interactionCreate(s, &i)
	}
}

// decodeLenient unmarshals raw into v, and when that fails, unmarshals it
// again with every "components" array removed.
func decodeLenient(raw []byte, v any) error {
	err := json.Unmarshal(raw, v)
	if err == nil {
		return nil
	}
	var tree any
	if json.Unmarshal(raw, &tree) != nil {
		return err
	}
	stripped, mErr := json.Marshal(withoutComponents(tree))
	if mErr != nil {
		return err
	}
	if err2 := json.Unmarshal(stripped, v); err2 != nil {
		return fmt.Errorf("%w (and without components: %v)", err, err2)
	}
	return nil
}

func withoutComponents(v any) any {
	switch t := v.(type) {
	case map[string]any:
		delete(t, "components")
		for k, c := range t {
			t[k] = withoutComponents(c)
		}
	case []any:
		for i, c := range t {
			t[i] = withoutComponents(c)
		}
	}
	return v
}
