package bot

import (
	"strings"
	"testing"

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

func TestWithMediaLinks(t *testing.T) {
	tests := []struct {
		name    string
		content string
		urls    []string
		want    string
	}{
		{"none", "**A** hi", nil, "**A** hi"},
		{"video", "**A** hi", []string{"https://p/a.mp4"}, "**A** hi [[mp4]](https://p/a.mp4)"},
		{"photo", "**A** hi", []string{"https://p/a.jpg"}, "**A** hi [[jpg]](https://p/a.jpg)"},
		{"gallery", "**A**", []string{"https://p/a.mp4", "https://p/a-1.jpg"}, "**A** [[1]](https://p/a.mp4) [[2]](https://p/a-1.jpg)"},
		{"placeholder", ".", []string{"https://p/a.mp4"}, "[[mp4]](https://p/a.mp4)"},
		{"empty", "", []string{"https://p/a.mp4"}, "[[mp4]](https://p/a.mp4)"},
	}
	for _, tt := range tests {
		if got := withMediaLinks(tt.content, tt.urls); got != tt.want {
			t.Errorf("%s: withMediaLinks = %q, want %q", tt.name, got, tt.want)
		}
	}
}
