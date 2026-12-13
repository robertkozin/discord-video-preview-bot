package preview

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func box(typ string, children ...string) string {
	payload := strings.Join(children, "")
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(8+len(payload)))
	return string(b) + typ + payload
}

func trak(handler string) string {
	return box("trak", box("tkhd", "\x00\x00\x00\x00"), box("mdia", box("mdhd", "\x00\x00\x00\x00"), box("hdlr", "\x00\x00\x00\x00\x00\x00\x00\x00"+handler+"\x00\x00\x00\x00")))
}

var (
	ftyp         = box("ftyp", "isom\x00\x00\x02\x00isomiso2avc1mp41")
	muteMP4      = ftyp + box("moov", box("mvhd", "\x00\x00\x00\x00"), trak("vide")) + box("mdat", "xxxx")
	withSoundMP4 = ftyp + box("moov", box("mvhd", "\x00\x00\x00\x00"), trak("vide"), trak("soun")) + box("mdat", "xxxx")
)

func TestMP4HasAudio(t *testing.T) {
	for name, c := range map[string]struct {
		body         string
		hasAudio, ok bool
	}{
		"mute":       {muteMP4, false, true},
		"with sound": {withSoundMP4, true, true},
		"no moov":    {mp4Body, false, false},
		"truncated":  {withSoundMP4[:len(ftyp)+20], false, false},
		"garbage":    {"\xff\xff\xff\xffmoov", false, false},
	} {
		hasAudio, ok := mp4HasAudio([]byte(c.body))
		if hasAudio != c.hasAudio || ok != c.ok {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", name, hasAudio, ok, c.hasAudio, c.ok)
		}
	}
}

// Real files from ffmpeg, including a fragmented one like Instagram's DASH.
func TestMP4HasAudioFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	encode := func(audio bool, extra ...string) []byte {
		args := []string{"-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=64x48:duration=1"}
		if audio {
			args = append(args, "-f", "lavfi", "-i", "sine=duration=1", "-c:a", "aac")
		}
		args = append(args, "-c:v", "libx264")
		args = append(args, extra...)
		path := filepath.Join(t.TempDir(), "out.mp4")
		args = append(args, "-shortest", path)
		if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't encode: %v: %s", err, out)
		}
		out, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	frag := []string{"-movflags", "frag_keyframe+empty_moov"}
	for name, c := range map[string]struct {
		body []byte
		want bool
	}{
		"mute":             {encode(false), false},
		"with sound":       {encode(true), true},
		"mute, frag":       {encode(false, frag...), false},
		"with sound, frag": {encode(true, frag...), true},
	} {
		if hasAudio, ok := mp4HasAudio(c.body); !ok || hasAudio != c.want {
			t.Errorf("%s: got (%v, %v), want (%v, true)", name, hasAudio, ok, c.want)
		}
	}
}

// failingExtractor never gets anything.
type failingExtractor struct{ calls int }

func (f *failingExtractor) IsSupported(string) bool { return true }
func (f *failingExtractor) Extract(context.Context, string) ([]string, error) {
	f.calls++
	return nil, errors.New("blocked")
}

// A reel that downloads without sound (cobalt's file for a reel with licensed
// music) is kept only until another extractor gets it with sound.
func TestMuteReelTriesNextExtractor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mute.mp4" {
			_, _ = w.Write([]byte(muteMP4))
			return
		}
		_, _ = w.Write([]byte(withSoundMP4))
	}))
	defer srv.Close()
	const reel = "https://www.instagram.com/reel/Dg1cz8ph8NA/"

	mute := &staticExtractor{urls: []string{srv.URL + "/mute.mp4"}}
	sound := &staticExtractor{urls: []string{srv.URL + "/sound.mp4"}}
	reup := &Reuploader{Extractors: []Extractor{mute, sound}, Destination: DiscardDestination{}, PublicURL: "https://example.test/"}
	res, err := reup.Reupload(context.Background(), reel)
	if err != nil || mute.calls != 1 || sound.calls != 1 || res.Extractor != extractorName(sound) {
		t.Errorf("mute then sound: extractor %q, calls %d/%d, err %v; want the second", res.Extractor, mute.calls, sound.calls, err)
	}

	// the rest failing still posts the mute video
	mute = &staticExtractor{urls: []string{srv.URL + "/mute.mp4"}}
	failing := &failingExtractor{}
	reup = &Reuploader{Extractors: []Extractor{mute, failing}, Destination: DiscardDestination{}, PublicURL: "https://example.test/"}
	res, err = reup.Reupload(context.Background(), reel)
	if err != nil || failing.calls != 1 || len(res.Links) != 1 || !strings.HasSuffix(res.Links[0], ".mp4") {
		t.Errorf("mute then failing: links %v, err %v; want the mute mp4", res.Links, err)
	}

	// a second mute video is taken as the post being silent; the rest aren't tried
	first := &staticExtractor{urls: []string{srv.URL + "/mute.mp4"}}
	second := &staticExtractor{urls: []string{srv.URL + "/mute.mp4"}}
	third := &staticExtractor{urls: []string{srv.URL + "/sound.mp4"}}
	reup = &Reuploader{Extractors: []Extractor{first, second, third}, Destination: DiscardDestination{}, PublicURL: "https://example.test/"}
	res, err = reup.Reupload(context.Background(), reel)
	if err != nil || second.calls != 1 || third.calls != 0 {
		t.Errorf("two mute: calls %d/%d/%d, err %v; want the third untried", first.calls, second.calls, third.calls, err)
	}

	// photo posts and other sites don't care about sound
	only := &staticExtractor{urls: []string{srv.URL + "/mute.mp4"}}
	next := &staticExtractor{urls: []string{srv.URL + "/sound.mp4"}}
	reup = &Reuploader{Extractors: []Extractor{only, next}, Destination: DiscardDestination{}, PublicURL: "https://example.test/"}
	if _, err := reup.Reupload(context.Background(), "https://x.com/a/status/1"); err != nil || next.calls != 0 {
		t.Errorf("x post: next calls %d, err %v; want the mute video kept", next.calls, err)
	}
}
