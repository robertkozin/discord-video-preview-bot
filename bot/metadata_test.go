package bot

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/robertkozin/discord-video-preview-bot/preview"
)

func TestMetadataText(t *testing.T) {
	tests := []struct {
		name string
		m    *preview.Metadata
		want string
	}{
		{"nil", nil, ""},
		{"stats only", &preview.Metadata{Likes: 5}, ""},
		{"x post", &preview.Metadata{Author: "Jack", AuthorHandle: "jack", Description: "just setting up my twttr"}, "**Jack** just setting up my twttr"},
		{"title wins over author", &preview.Metadata{Title: "A title", Author: "Someone", Description: "caption"}, "**A title** caption"},
		{"handle when no name", &preview.Metadata{AuthorHandle: "jack", Description: "hi"}, "**jack** hi"},
		{"first line only", &preview.Metadata{Author: "A", Description: "\n first \nsecond"}, "**A** first"},
		{"description repeats title", &preview.Metadata{Title: "same", Description: "same"}, "**same**"},
		{"no author", &preview.Metadata{Description: "just text"}, "just text"},
		{"links don't embed", &preview.Metadata{Author: "A", Description: "see https://example.com/x"}, "**A** see <https://example.com/x>"},
	}
	for _, tt := range tests {
		if got := metadataText(tt.m); got != tt.want {
			t.Errorf("%s: metadataText = %q, want %q", tt.name, got, tt.want)
		}
	}

	long := metadataText(&preview.Metadata{Author: "A", Description: strings.Repeat("é", 1000)})
	if n := len([]rune(long)); n > maxDescriptionRunes+10 {
		t.Errorf("long description not truncated: %d runes", n)
	}
}

func TestReplyComponents(t *testing.T) {
	gallery := discordgo.MediaGallery{}

	one := replyComponents("**A** hi", []string{"https://p/a.mp4"}, gallery)
	if len(one) != 2 {
		t.Fatalf("one file: %d components, want section + gallery", len(one))
	}
	sec, ok := one[0].(discordgo.Section)
	if !ok {
		t.Fatalf("one file: first component is %T, want Section", one[0])
	}
	b, err := json.Marshal(sec.Accessory)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":2,"style":5,"emoji":{"name":"🔗"},"url":"https://p/a.mp4"}`; string(b) != want {
		t.Errorf("one file: accessory = %s, want %s", b, want)
	}
	if txt := sec.Components[0].(discordgo.TextDisplay); txt.Content != "**A** hi" {
		t.Errorf("one file: text = %q", txt.Content)
	}

	var urls []string
	for i := range 7 {
		urls = append(urls, fmt.Sprintf("https://p/a-%d.jpg", i))
	}
	many := replyComponents("", urls, gallery)
	if len(many) != 4 {
		t.Fatalf("7 files: %d components, want text + gallery + 2 rows", len(many))
	}
	if txt := many[0].(discordgo.TextDisplay); txt.Content != "." {
		t.Errorf("empty text = %q, want placeholder", txt.Content)
	}
	row1, row2 := many[2].(discordgo.ActionsRow), many[3].(discordgo.ActionsRow)
	if len(row1.Components) != 5 || len(row2.Components) != 2 {
		t.Errorf("rows have %d and %d buttons, want 5 and 2", len(row1.Components), len(row2.Components))
	}
	if last := row2.Components[1].(emojiLinkButton); last.URL != urls[6] {
		t.Errorf("last button = %+v", last)
	}
}
