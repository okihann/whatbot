package utils

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// InstagramMediaItem represents a single photo or video extracted from an
// Instagram post, Reel, or carousel.
type InstagramMediaItem struct {
	URL     string
	IsVideo bool
}

// InstagramMedia holds resolved metadata and media items for an Instagram link.
type InstagramMedia struct {
	Shortcode string
	Author    string
	Caption   string
	Items     []InstagramMediaItem
}

var (
	igShortcodeRegex = regexp.MustCompile(`(?i)/(?:reel|reels|p|tv)/([A-Za-z0-9_-]{5,})`)
	igEmbedImgRegex  = regexp.MustCompile(`(?is)<img[^>]+class="[^"]*EmbeddedMediaImage[^"]*"[^>]+src="([^"]+)"`)
	igEmbedImgAltRe  = regexp.MustCompile(`(?is)<img[^>]+src="([^"]+)"[^>]+class="[^"]*EmbeddedMediaImage[^"]*"`)
	igVideoTagRegex  = regexp.MustCompile(`(?is)<video[^>]+src="([^"]+)"`)
	igOGVideoRegex   = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:video(?::secure_url)?["'][^>]+content=["']([^"']+)["']`)
	igOGVideoAltRe   = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:video(?::secure_url)?["']`)
	igOGImageRegex   = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:image["'][^>]+content=["']([^"']+)["']`)
	igOGImageAltRe   = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:image["']`)
	igVideoURLJSONRe = regexp.MustCompile(`"video_url"\s*:\s*"((?:\\.|[^"\\])+)"`)
	igDispURLJSONRe  = regexp.MustCompile(`"display_url"\s*:\s*"((?:\\.|[^"\\])+)"`)
	igUsernameJSONRe = regexp.MustCompile(`"username"\s*:\s*"([A-Za-z0-9._]{1,64})"`)
)

// IsInstagramURL reports whether rawURL points to Instagram.
func IsInstagramURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "instagram.com" || strings.HasSuffix(host, ".instagram.com") || host == "instagr.am"
}

// ExtractInstagramShortcode returns the post/reel shortcode from an Instagram URL.
func ExtractInstagramShortcode(rawURL string) string {
	m := igShortcodeRegex.FindStringSubmatch(rawURL)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func resolveInstagramRedirect(ctx context.Context, rawURL string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return rawURL
	}
	req.Header.Set("User-Agent", BrowserUserAgent)
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return rawURL
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)
	if resp.Request != nil && resp.Request.URL != nil {
		return resp.Request.URL.String()
	}
	return rawURL
}

func unescapeIGJSONString(raw string) string {
	var s string
	if err := json.Unmarshal([]byte(`"`+raw+`"`), &s); err == nil {
		return s
	}
	s = strings.ReplaceAll(raw, `\/`, `/`)
	s = strings.ReplaceAll(s, `\u0026`, `&`)
	return html.UnescapeString(s)
}

func appendUniqueIGItem(items []InstagramMediaItem, seen map[string]bool, rawURL string, isVideo bool) []InstagramMediaItem {
	u := strings.TrimSpace(html.UnescapeString(rawURL))
	if u == "" || (!strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://")) {
		return items
	}
	if seen[u] {
		return items
	}
	seen[u] = true
	return append(items, InstagramMediaItem{URL: u, IsVideo: isVideo})
}

// ParseInstagramGraphQLJSON parses Instagram GraphQL / shortcode_media JSON
// responses (handling Reels, single photos, and multi-item carousels).
func ParseInstagramGraphQLJSON(body []byte) (*InstagramMedia, error) {
	type mediaNode struct {
		Shortcode  string `json:"shortcode"`
		IsVideo    bool   `json:"is_video"`
		VideoURL   string `json:"video_url"`
		DisplayURL string `json:"display_url"`
		Owner      struct {
			Username string `json:"username"`
		} `json:"owner"`
		EdgeMediaToCaption struct {
			Edges []struct {
				Node struct {
					Text string `json:"text"`
				} `json:"node"`
			} `json:"edges"`
		} `json:"edge_media_to_caption"`
		EdgeSidecarToChildren struct {
			Edges []struct {
				Node struct {
					IsVideo    bool   `json:"is_video"`
					VideoURL   string `json:"video_url"`
					DisplayURL string `json:"display_url"`
				} `json:"node"`
			} `json:"edges"`
		} `json:"edge_sidecar_to_children"`
	}

	var wrap struct {
		Data struct {
			XdtShortcodeMedia *mediaNode `json:"xdt_shortcode_media"`
			ShortcodeMedia    *mediaNode `json:"shortcode_media"`
		} `json:"data"`
		GraphQL struct {
			ShortcodeMedia *mediaNode `json:"shortcode_media"`
		} `json:"graphql"`
		ShortcodeMedia *mediaNode `json:"shortcode_media"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return nil, err
	}
	node := wrap.Data.XdtShortcodeMedia
	if node == nil {
		node = wrap.Data.ShortcodeMedia
	}
	if node == nil {
		node = wrap.GraphQL.ShortcodeMedia
	}
	if node == nil {
		node = wrap.ShortcodeMedia
	}
	if node == nil {
		return nil, fmt.Errorf("no shortcode_media in response")
	}

	res := &InstagramMedia{
		Shortcode: node.Shortcode,
		Author:    node.Owner.Username,
	}
	if len(node.EdgeMediaToCaption.Edges) > 0 {
		res.Caption = strings.TrimSpace(node.EdgeMediaToCaption.Edges[0].Node.Text)
	}

	seen := map[string]bool{}
	if len(node.EdgeSidecarToChildren.Edges) > 0 {
		for _, edge := range node.EdgeSidecarToChildren.Edges {
			c := edge.Node
			if c.IsVideo && c.VideoURL != "" {
				res.Items = appendUniqueIGItem(res.Items, seen, c.VideoURL, true)
			} else if c.DisplayURL != "" {
				res.Items = appendUniqueIGItem(res.Items, seen, c.DisplayURL, false)
			}
		}
	} else if node.IsVideo && node.VideoURL != "" {
		res.Items = appendUniqueIGItem(res.Items, seen, node.VideoURL, true)
	} else if node.DisplayURL != "" {
		res.Items = appendUniqueIGItem(res.Items, seen, node.DisplayURL, false)
	}

	if len(res.Items) == 0 {
		return nil, fmt.Errorf("no media URLs in Instagram JSON")
	}
	return res, nil
}

// ParseInstagramEmbedHTML extracts media URLs from Instagram's public
// /embed/captioned/ HTML page or OpenGraph proxy pages.
func ParseInstagramEmbedHTML(pageHTML string) *InstagramMedia {
	res := &InstagramMedia{}
	seen := map[string]bool{}

	// 1. Try extracting embedded JSON blob containing shortcode_media (carousels + reels).
	if idx := strings.Index(pageHTML, `"shortcode_media"`); idx >= 0 {
		// Unescape JS string-embedded JSON (\"shortcode_media\") if needed.
		sub := pageHTML[idx:]
		if len(sub) > 120000 {
			sub = sub[:120000]
		}
		// Direct JSON scan for video_url & display_url inside gql_data
		if um := igUsernameJSONRe.FindStringSubmatch(sub); len(um) >= 2 {
			res.Author = um[1]
		}
		for _, m := range igVideoURLJSONRe.FindAllStringSubmatch(sub, 10) {
			res.Items = appendUniqueIGItem(res.Items, seen, unescapeIGJSONString(m[1]), true)
		}
		if len(res.Items) == 0 {
			for _, m := range igDispURLJSONRe.FindAllStringSubmatch(sub, 10) {
				u := unescapeIGJSONString(m[1])
				// Skip tiny profile avatars when real post display_urls exist
				if strings.Contains(u, "s150x150") {
					continue
				}
				res.Items = appendUniqueIGItem(res.Items, seen, u, false)
			}
		}
	}

	// Also handle JS-escaped JSON inside window.__additionalDataLoaded / PolarisEmbedData
	if len(res.Items) == 0 && strings.Contains(pageHTML, `\"video_url\"`) {
		unescaped := strings.ReplaceAll(pageHTML, `\"`, `"`)
		unescaped = strings.ReplaceAll(unescaped, `\\u0026`, `&`)
		unescaped = strings.ReplaceAll(unescaped, `\/`, `/`)
		for _, m := range igVideoURLJSONRe.FindAllStringSubmatch(unescaped, 10) {
			res.Items = appendUniqueIGItem(res.Items, seen, unescapeIGJSONString(m[1]), true)
		}
	}

	// 2. HTML <video src=...> or <meta property="og:video">
	if len(res.Items) == 0 {
		for _, re := range []*regexp.Regexp{igVideoTagRegex, igOGVideoRegex, igOGVideoAltRe} {
			for _, m := range re.FindAllStringSubmatch(pageHTML, 5) {
				res.Items = appendUniqueIGItem(res.Items, seen, m[1], true)
			}
		}
	}

	// 3. HTML <img class="EmbeddedMediaImage" src=...> or <meta property="og:image">
	if len(res.Items) == 0 {
		for _, re := range []*regexp.Regexp{igEmbedImgRegex, igEmbedImgAltRe, igOGImageRegex, igOGImageAltRe} {
			for _, m := range re.FindAllStringSubmatch(pageHTML, 5) {
				u := html.UnescapeString(m[1])
				if strings.Contains(u, "static.cdninstagram.com/rsrc") {
					continue
				}
				res.Items = appendUniqueIGItem(res.Items, seen, u, false)
			}
			if len(res.Items) > 0 {
				break
			}
		}
	}

	return res
}

// FetchInstagramMedia resolves an Instagram Reel, photo, or carousel URL using
// multiple public no-login strategies (public embed page, GraphQL query, and
// OpenGraph embed proxies).
func FetchInstagramMedia(ctx context.Context, rawURL string) (*InstagramMedia, error) {
	targetURL := strings.TrimSpace(rawURL)
	if strings.Contains(strings.ToLower(targetURL), "/share/") {
		targetURL = resolveInstagramRedirect(ctx, targetURL)
	}
	code := ExtractInstagramShortcode(targetURL)
	if code == "" {
		return nil, fmt.Errorf("could not find Instagram post/reel shortcode in URL")
	}

	// Strategy 1: Public embed/captioned pages (supports photos, carousels, and many reels).
	embedURLs := []string{
		fmt.Sprintf("https://www.instagram.com/p/%s/embed/captioned/", code),
		fmt.Sprintf("https://www.instagram.com/reel/%s/embed/captioned/", code),
	}
	for _, eu := range embedURLs {
		body, _, err := DownloadHTTPBytes(ctx, eu, map[string]string{
			"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
			"Accept-Language": "en-US,en;q=0.9",
			"Referer":         "https://www.instagram.com/",
		})
		if err != nil || len(body) == 0 {
			continue
		}
		if parsed := ParseInstagramEmbedHTML(string(body)); parsed != nil && len(parsed.Items) > 0 {
			parsed.Shortcode = code
			return parsed, nil
		}
	}

	// Strategy 2: Instagram GraphQL web query endpoint (no login needed for public posts).
	form := url.Values{}
	form.Set("variables", fmt.Sprintf(`{"shortcode":"%s","fetch_tagged_user_count":null,"hoisted_comment_id":null,"hoisted_reply_id":null}`, code))
	form.Set("doc_id", "8845758582119845")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.instagram.com/graphql/query", strings.NewReader(form.Encode()))
	if err == nil {
		req.Header.Set("User-Agent", BrowserUserAgent)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-IG-App-ID", "936619743392459")
		req.Header.Set("X-ASBD-ID", "129477")
		req.Header.Set("X-CSRFToken", "missing")
		req.Header.Set("Origin", "https://www.instagram.com")
		req.Header.Set("Referer", fmt.Sprintf("https://www.instagram.com/p/%s/", code))
		if resp, doErr := (&http.Client{Timeout: 15 * time.Second}).Do(req); doErr == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
			resp.Body.Close()
			if resp.StatusCode == 200 {
				if parsed, pErr := ParseInstagramGraphQLJSON(body); pErr == nil && len(parsed.Items) > 0 {
					parsed.Shortcode = code
					return parsed, nil
				}
			}
		}
	}

	// Strategy 3: OpenGraph proxy fallback (ddinstagram / vxinstagram) for IP-throttled servers.
	proxies := []string{
		fmt.Sprintf("https://www.ddinstagram.com/p/%s/", code),
		fmt.Sprintf("https://www.vxinstagram.com/p/%s/", code),
	}
	for _, pu := range proxies {
		body, _, err := DownloadHTTPBytes(ctx, pu, map[string]string{
			"User-Agent": "TelegramBot (like TwitterBot)",
			"Accept":     "text/html",
		})
		if err != nil || len(body) == 0 {
			continue
		}
		if parsed := ParseInstagramEmbedHTML(string(body)); parsed != nil && len(parsed.Items) > 0 {
			parsed.Shortcode = code
			return parsed, nil
		}
	}

	return nil, fmt.Errorf("Instagram did not return public media for shortcode %s", code)
}
