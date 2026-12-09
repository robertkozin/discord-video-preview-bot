package bot

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robertkozin/discord-video-preview-bot/preview"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/bwmarrin/discordgo"
)

var (
	tracer     = otel.Tracer("bot")
	urlPattern = regexp.MustCompile(`https://\S+`)
)

type Discord struct {
	id      string
	session *discordgo.Session
	// the newest message id per channel, written by the (synchronous) event
	// handler and read by the reply goroutines
	lastMu             sync.Mutex
	lastChannelMessage map[string]string

	Token      string
	Reuploader preview.Reuploader
}

func (b *Discord) Start() error {
	dg, _ := discordgo.New("Bot " + b.Token)
	b.session = dg

	dg.Identify.Intents = discordgo.IntentGuildMessages | discordgo.IntentDirectMessages

	dg.SyncEvents = true
	dg.StateEnabled = false

	dg.AddHandler(b.readyHandler)
	// messages and interactions are decoded by rawEvent (events.go), which
	// survives component types discordgo doesn't know
	dg.AddHandler(b.rawEvent)

	err := dg.Open()
	if err != nil {
		return fmt.Errorf("dg.Open: %w", err)
	}

	return nil
}

func (b *Discord) Close() error {
	return b.session.Close()
}

func (b *Discord) readyHandler(s *discordgo.Session, m *discordgo.Ready) {
	b.id = m.User.ID
	go b.registerCommands(m.Application.ID)
}

// recoverHandler keeps a panic in an event handler from taking the bot down:
// discordgo runs handlers without a recover of its own.
func recoverHandler(event string) {
	if r := recover(); r != nil {
		fmt.Printf("discord: recovered panic in %s handler: %v\n%s", event, r, debug.Stack())
	}
}

func (b *Discord) setLastMessage(channelID, msgID string) {
	b.lastMu.Lock()
	defer b.lastMu.Unlock()
	if b.lastChannelMessage == nil {
		b.lastChannelMessage = make(map[string]string)
	}
	b.lastChannelMessage[channelID] = msgID
}

func (b *Discord) lastMessage(channelID string) string {
	b.lastMu.Lock()
	defer b.lastMu.Unlock()
	return b.lastChannelMessage[channelID]
}

func (b *Discord) messageCreateHandler(s *discordgo.Session, m *discordgo.MessageCreate) {
	if m.Message == nil || m.ID == "" {
		return
	}
	b.setLastMessage(m.ChannelID, m.ID)

	if m.Author == nil || m.Author.ID == b.id {
		return
	}

	url := urlPattern.FindString(m.Content)
	if url == "" {
		return
	}

	if !b.Reuploader.IsSupported(url) {
		return
	}

	ctx := context.Background()
	go b.replyToMessage(ctx, s, m, url)
}

func (b *Discord) replyToMessage(ctx context.Context, s *discordgo.Session, m *discordgo.MessageCreate, url string) {
	defer recoverHandler("reply")
	ctx, span := tracer.Start(ctx, "discord_reply", trace.WithAttributes(
		attribute.String("guild_id", m.GuildID),
		attribute.String("channel_id", m.ChannelID),
		attribute.String("message_id", m.ID),
		attribute.String("author_username", m.Author.Username),
	))
	defer span.End()

	// stop waiting for Discord's embed once the reply is done, so the
	// wait_for_embed span doesn't outlast it (it isn't read when the
	// extractors had metadata)
	embedCtx, stopEmbed := context.WithCancel(ctx)
	defer stopEmbed()
	embedCh := b.waitForEmbed(embedCtx, m)

	res, err := b.Reuploader.Reupload(ctx, url)
	if errors.Is(err, preview.ErrNoVideo) {
		// nothing to post (e.g. a text-only tweet), which isn't a failure
		span.SetAttributes(attribute.Bool("preview.no_video", true))
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(1, err.Error())
		return
	}

	if len(res.Links) > maxGalleryItems {
		// a gallery holds 10 at most; leave the link and its own embed alone
		span.SetAttributes(attribute.Bool("preview.too_many_items", true), attribute.Int("preview.files", len(res.Links)))
		return
	}

	// prefer what the extractors know about the post, and only fall back to
	// Discord's own embed (which can be slow or missing) when they had nothing
	text := metadataText(res.Metadata)
	span.SetAttributes(attribute.Bool("reply.text_from_metadata", text != ""))
	if text == "" {
		text = formatEmbedAsText(<-embedCh)
	}
	reply := b.buildReply(text, res.Links)

	go b.HideEmbeds(m.ChannelID, m.ID)

	// if there has been a message since then, reply
	if b.lastMessage(m.ChannelID) != m.ID {
		reply.Reference = m.Reference()
	}

	if err := b.send(ctx, s, m.ChannelID, reply); err != nil {
		span.RecordError(err)
		span.SetStatus(1, err.Error())
	}
}

// send posts the reply in its own span, to see how much of a reply's time is
// Discord's API (e.g. 2.8s after the reupload on one reply).
func (b *Discord) send(ctx context.Context, s *discordgo.Session, channelID string, reply *discordgo.MessageSend) (err error) {
	_, span := tracer.Start(ctx, "discord_send")
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(1, err.Error())
		}
		span.End()
	}()
	_, err = s.ChannelMessageSendComplex(channelID, reply)
	return err
}

func (b *Discord) waitForEmbed(ctx context.Context, mc *discordgo.MessageCreate) <-chan *discordgo.MessageEmbed {
	ret := make(chan *discordgo.MessageEmbed, 1)

	if len(mc.Embeds) > 0 {
		ret <- mc.Embeds[0]
		close(ret)
		return ret
	}

	go func() {
		ctx, span := tracer.Start(ctx, "wait_for_embed")
		defer span.End()
		var received atomic.Bool // set from the handler's goroutine
		defer func() { span.SetAttributes(attribute.Bool("embed.received", received.Load())) }()

		defer close(ret)
		ctx, cancel := context.WithTimeout(ctx, time.Second*3)
		defer cancel()
		removeHandler := b.session.AddHandler(func(s *discordgo.Session, mu *discordgo.MessageUpdate) {
			if mu.ID != mc.ID || len(mu.Embeds) == 0 {
				return
			}
			select {
			case <-ctx.Done():
				return
			case ret <- mu.Embeds[0]:
				received.Store(true)
				cancel()
			}
		})
		defer removeHandler()
		<-ctx.Done()
	}()

	return ret
}

// maxGalleryItems is how many items Discord allows in one media gallery.
const maxGalleryItems = 10

func (b *Discord) buildReply(content string, hostedURLs []string) *discordgo.MessageSend {
	galleryItems := make([]discordgo.MediaGalleryItem, len(hostedURLs))
	for i, hostedURL := range hostedURLs {
		galleryItems[i].Media = discordgo.UnfurledMediaItem{
			URL: hostedURL,
		}
	}

	messageSend := &discordgo.MessageSend{
		Components: []discordgo.MessageComponent{
			discordgo.TextDisplay{Content: withMediaLinks(content, hostedURLs)},
			discordgo.MediaGallery{Items: galleryItems},
		},
		Flags: discordgo.MessageFlagsIsComponentsV2,
		AllowedMentions: &discordgo.MessageAllowedMentions{
			Parse:       []discordgo.AllowedMentionType{},
			RepliedUser: true,
		},
	}

	return messageSend
}

// withMediaLinks appends direct links to the hosted files to the reply's text,
// since media in a gallery is hard to open outside Discord: "[mp4]" (the
// file's extension) for one file, "[1] [2] [3]" for a gallery. The brackets
// are part of the link text ([[mp4]](url)). Tested in a components v2 text
// display: link text with any emoji in it stays raw markdown. A "."
// placeholder (no text) is replaced by the links.
func withMediaLinks(content string, hostedURLs []string) string {
	var links string
	switch len(hostedURLs) {
	case 0:
		return content
	case 1:
		ext := strings.TrimPrefix(path.Ext(hostedURLs[0]), ".")
		if ext == "" {
			ext = "link"
		}
		links = "[[" + ext + "]](" + hostedURLs[0] + ")"
	default:
		parts := make([]string, len(hostedURLs))
		for i, u := range hostedURLs {
			parts[i] = "[[" + strconv.Itoa(i+1) + "]](" + u + ")"
		}
		links = strings.Join(parts, " ")
	}
	if content == "" || content == "." {
		return links
	}
	return content + " " + links
}

func (b *Discord) HideEmbeds(channelID, msgID string) {
	_, _ = b.session.RequestWithBucketID("PATCH", discordgo.EndpointChannelMessage(channelID, msgID), map[string]int{"flags": 4}, discordgo.EndpointChannelMessage(channelID, ""))
}

func formatEmbedAsText(embed *discordgo.MessageEmbed) string {
	if embed == nil {
		return "."
	}

	var (
		title string
		desc  string
	)

	if embed.Title != "" {
		title = embed.Title
	} else {
		if embed.Author != nil && embed.Author.Name != "" {
			title = embed.Author.Name
		} else if embed.Provider != nil && embed.Provider.Name != "" {
			title = embed.Provider.Name
		}
	}

	desc = embed.Description
	desc = preventURLEmbeds(desc)
	lines := strings.Split(desc, "\n")
	if len(lines) >= 1 {
		desc = lines[0]
	}

	if title != "" && desc != "" {
		return "**" + title + "**" + " " + desc
	} else if title != "" {
		return "**" + title + "**"
	} else if desc != "" {
		return desc
	}

	return "."
}

var _urlPattern = regexp.MustCompile(`https?://\S+`)

func preventURLEmbeds(url string) string {
	return _urlPattern.ReplaceAllString(url, `<$0>`)
}
