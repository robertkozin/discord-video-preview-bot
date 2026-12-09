package preview

import (
	"net/url"
	"testing"
)

func TestTikTokShortLinkClassification(t *testing.T) {
	short := map[string]bool{
		"https://www.tiktok.com/t/ZP9faBukAWb6R-HriUm/":   true,
		"https://pro.tiktok.com/t/ZP9fa6RGH7C4K-F40qZ/":   true,
		"https://vm.tiktok.com/ZMabc123/":                 true,
		"https://vt.tiktok.com/ZSabc123/":                 true,
		"https://www.tiktok.com/@user/video/123":          false,
		"https://www.tiktok.com/t/":                       false,
		"https://www.instagram.com/t/ZP9faBukAWb6R-HriUm": false,
	}
	for raw, want := range short {
		u, _ := url.Parse(raw)
		if got := isTikTokShortLink(u); got != want {
			t.Errorf("isTikTokShortLink(%s) = %v, want %v", raw, got, want)
		}
	}

	igShare := map[string]bool{
		"https://www.instagram.com/share/BAT9Alj7tF":       true,
		"https://instagram.com/share/reel/BAT9Alj7tF/":     true,
		"https://www.instagram.com/share/p/BAT9Alj7tF/?x=": true,
		"https://www.instagram.com/share/":                 false,
		"https://www.instagram.com/reel/Dga8PvrIYAj/":      false,
		"https://www.tiktok.com/share/BAT9Alj7tF":          false,
	}
	for raw, want := range igShare {
		u, _ := url.Parse(raw)
		if got := isInstagramShareLink(u); got != want {
			t.Errorf("isInstagramShareLink(%s) = %v, want %v", raw, got, want)
		}
		if got := IsShortLink(raw); got != want {
			t.Errorf("IsShortLink(%s) = %v, want %v", raw, got, want)
		}
	}

	nonVideo := map[string]bool{
		"https://www.tiktok.com/view/product/1732837595416859453?_d=x":   true,
		"https://www.tiktok.com/ug/incentive/share/push_coin?aid=473824": true,
		"https://www.tiktok.com/@user/video/123":                         false,
		"https://www.tiktok.com/@user/photo/123":                         false,
		"https://www.tiktok.com/@bosslifeb/live":                         true,
		"https://www.tiktok.com/@bosslifeb?_t=x":                         true,
		"https://www.tiktok.com/":                                        false,
		"https://example.com/view/product/1":                             false,
	}
	for raw, want := range nonVideo {
		u, _ := url.Parse(raw)
		if got := tikTokNonVideo(u); got != want {
			t.Errorf("tikTokNonVideo(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestInstagramLoginPage(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://www.instagram.com/accounts/login/?next=%2Fshare%2F_nw8cpAuH&is_from_rle": true,
		"https://www.instagram.com/challenge/?next=/":                                     true,
		"https://www.instagram.com/reel/DgMnQ4DBw3m/":                                     false,
		"https://www.tiktok.com/accounts/login":                                           false,
	} {
		u, _ := url.Parse(raw)
		if got := instagramLoginPage(u); got != want {
			t.Errorf("instagramLoginPage(%s) = %v, want %v", raw, got, want)
		}
	}
}
