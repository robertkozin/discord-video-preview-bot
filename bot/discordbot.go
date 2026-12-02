package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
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
	id                 string
	session            *discordgo.Session
	inFlightMessages   map[string]chan *discordgo.Message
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
	dg.AddHandler(b.messageCreateHandler)
	dg.AddHandler(b.messageUpdate)
	dg.AddHandler(b.interactionCreate)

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
	if b.lastChannelMessage == nil {
		b.lastChannelMessage = make(map[string]string)
	}
}

func (b *Discord) messageCreateHandler(s *discordgo.Session, m *discordgo.MessageCreate) {
	b.lastChannelMessage[m.ChannelID] = m.ID

	if m.Author.ID == b.id {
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
	if lastMsg := b.lastChannelMessage[m.ChannelID]; lastMsg != m.ID {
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
		Components: replyComponents(content, hostedURLs, discordgo.MediaGallery{Items: galleryItems}),
		Flags:      discordgo.MessageFlagsIsComponentsV2,
		AllowedMentions: &discordgo.MessageAllowedMentions{
			Parse:       []discordgo.AllowedMentionType{},
			RepliedUser: true,
		},
	}

	return messageSend
}

// linkButtonsPerRow is how many buttons Discord allows in one action row.
const linkButtonsPerRow = 5

// replyComponents lays out the reply with 🔗 link buttons to the hosted files,
// since media in a gallery is hard to open outside Discord (a text display
// left [🔗](url) as raw text). One file gets its button beside the text (a
// section accessory); a gallery gets rows of buttons under it, one per item in
// gallery order.
func replyComponents(content string, hostedURLs []string, gallery discordgo.MediaGallery) []discordgo.MessageComponent {
	if content == "" {
		content = "."
	}
	text := discordgo.TextDisplay{Content: content}

	if len(hostedURLs) == 1 {
		return []discordgo.MessageComponent{
			discordgo.Section{
				Components: []discordgo.MessageComponent{text},
				Accessory:  emojiLinkButton{URL: hostedURLs[0]},
			},
			gallery,
		}
	}

	components := []discordgo.MessageComponent{text, gallery}
	var row []discordgo.MessageComponent
	for i, u := range hostedURLs {
		row = append(row, emojiLinkButton{URL: u})
		if len(row) == linkButtonsPerRow || i == len(hostedURLs)-1 {
			components = append(components, discordgo.ActionsRow{Components: row})
			row = nil
		}
	}
	return components
}

// emojiLinkButton is a link button showing only 🔗. discordgo.Button always
// sends a "label" (empty here), so this leaves it out.
type emojiLinkButton struct {
	URL string
}

func (emojiLinkButton) Type() discordgo.ComponentType { return discordgo.ButtonComponent }

func (b emojiLinkButton) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Type  discordgo.ComponentType  `json:"type"`
		Style discordgo.ButtonStyle    `json:"style"`
		Emoji discordgo.ComponentEmoji `json:"emoji"`
		URL   string                   `json:"url"`
	}{discordgo.ButtonComponent, discordgo.LinkButton, discordgo.ComponentEmoji{Name: "🔗"}, b.URL})
}

func (b *Discord) messageUpdate(s *discordgo.Session, m *discordgo.MessageUpdate) {
	if updateCh, ok := b.inFlightMessages[m.ID]; ok {
		updateCh <- m.Message
	}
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
