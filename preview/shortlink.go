package preview

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

// shortLinkClient doesn't follow redirects, so a short link's target can be
// read from its Location header.
var shortLinkClient = &http.Client{
	Transport:     http.DefaultTransport,
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// isTikTokShortLink reports whether rawURL is a TikTok share link that only
// redirects somewhere: vm.tiktok.com/<code>, vt.tiktok.com/<code> or
// (www|m|pro.)tiktok.com/t/<code>.
func isTikTokShortLink(u *url.URL) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	segs := pathSegments(u.Path)
	switch host {
	case "vm.tiktok.com", "vt.tiktok.com":
		return len(segs) > 0
	case "tiktok.com", "m.tiktok.com", "pro.tiktok.com":
		return len(segs) >= 2 && segs[0] == "t"
	}
	return false
}

// isInstagramShareLink reports whether u is an Instagram share link
// (instagram.com/share/<code>, also /share/reel/<code> and /share/p/<code>),
// which only redirects to the post.
func isInstagramShareLink(u *url.URL) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	segs := pathSegments(u.Path)
	return host == "instagram.com" && len(segs) >= 2 && segs[0] == "share"
}

// isShortLink reports whether u is a share link resolveShortLink follows.
func isShortLink(u *url.URL) bool {
	return isTikTokShortLink(u) || isInstagramShareLink(u)
}

// IsShortLink reports whether rawURL is a share link that Reupload resolves to
// a post url before choosing an extractor, so no extractor has to match it.
func IsShortLink(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && isShortLink(u)
}

// instagramShareUserAgent gets a 302 to the post for an Instagram share link;
// a browser User-Agent gets a 200 page instead, and Discordbot a redirect to
// the same link with a trailing slash.
const instagramShareUserAgent = "curl/8.5.0"

// tikTokNonVideo reports whether a TikTok url is a page that is never a video:
// a TikTok Shop product, a referral/rewards campaign, a live stream or a
// profile, which share links often point at.
func tikTokNonVideo(u *url.URL) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host != "tiktok.com" && !strings.HasSuffix(host, ".tiktok.com") {
		return false
	}
	segs := pathSegments(u.Path)
	if len(segs) == 0 {
		return false // the home page can also be a block or region redirect
	}
	switch segs[0] {
	case "view", "ug", "shop", "product", "coupon":
		return true
	}
	if strings.HasPrefix(segs[0], "@") {
		// /@user is a profile and /@user/live a stream; posts are /@user/video|photo/<id>
		return len(segs) == 1 || segs[1] == "live"
	}
	return false
}

// resolveShortLink follows a TikTok or Instagram share link's redirects to the
// page it stands for, so the extractors get a /@user/video/<id> or /reel/<code>
// url (tikwm and cobalt can't resolve some TikTok short links themselves, and
// no Instagram extractor matches /share/ links). A TikTok link to a shop or
// referral page is ErrNoVideo. Any other url, or a short link that can't be
// resolved, is returned unchanged for the extractors to try.
func resolveShortLink(ctx context.Context, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !isShortLink(u) {
		return rawURL, nil
	}

	ctx, span := tracer.Start(ctx, "resolve_short_link")
	defer EndSpan(span, &err)
	span.SetAttributes(attribute.String("short_link", rawURL))

	userAgent := ""
	if isInstagramShareLink(u) {
		userAgent = instagramShareUserAgent
	}

	current := u
	for hop := 0; hop < 3 && isShortLink(current); hop++ {
		next, ok := redirectTarget(ctx, current, userAgent)
		if !ok {
			span.SetAttributes(attribute.Bool("short_link.resolved", false))
			return rawURL, nil
		}
		current = next
	}
	span.SetAttributes(attribute.Bool("short_link.resolved", true), attribute.String("short_link.target", truncate(current.String(), 300)))

	if instagramLoginPage(current) {
		// Instagram sends a rate-limited exit to its login page instead of
		// the post; never hand that url on (it isn't the post, and every such
		// link would share one cache key)
		err = fmt.Errorf("instagram share link redirected to login (rate limited?): %s", rawURL)
		return "", err
	}
	if tikTokNonVideo(current) {
		err = fmt.Errorf("tiktok short link points to a non-video page (%s): %w", current.Path, ErrNoVideo)
		return "", err
	}
	if isShortLink(current) {
		return rawURL, nil // still a short link after a few hops
	}
	return current.String(), nil
}

// instagramLoginPage reports whether u is Instagram's login or challenge page.
func instagramLoginPage(u *url.URL) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	segs := pathSegments(u.Path)
	return host == "instagram.com" && len(segs) > 0 && (segs[0] == "accounts" || segs[0] == "challenge")
}

// redirectTarget asks for u and returns where it redirects to. An empty
// userAgent uses the shared browser one.
func redirectTarget(ctx context.Context, u *url.URL, userAgent string) (*url.URL, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, false
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := httpDoWith(shortLinkClient, req)
	if err != nil {
		return nil, false
	}
	resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return nil, false
	}
	next, err := resp.Request.URL.Parse(resp.Header.Get("Location"))
	if err != nil || next.Host == "" {
		return nil, false
	}
	return next, true
}
