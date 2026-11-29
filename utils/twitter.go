package utils

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// TwitterMediaItem represents a single photo, video, or GIF from a tweet.
type TwitterMediaItem struct {
	URL     string
	IsVideo bool
}

// TwitterMedia holds parsed tweet metadata and media items from FxTwitter.
type TwitterMedia struct {
	Author string
	Text   string
	Items  []TwitterMediaItem
}

var tweetStatusRegex = regexp.MustCompile(`(?i)/(?:([A-Za-z0-9_]{1,32})/)?status(?:es)?/(\d+)`)

// IsTwitterURL reports whether rawURL points to Twitter or X.
func IsTwitterURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "twitter.com" || strings.HasSuffix(host, ".twitter.com") ||
		host == "x.com" || strings.HasSuffix(host, ".x.com") ||
		host == "fxtwitter.com" || host == "vxtwitter.com"
}

// ParseFxTwitterJSON parses the JSON response from api.fxtwitter.com.
func ParseFxTwitterJSON(body []byte) (*TwitterMedia, error) {
	var resp struct {
		Code  int `json:"code"`
		Tweet struct {
			Text   string `json:"text"`
			Author struct {
				ScreenName string `json:"screen_name"`
			} `json:"author"`
			Media struct {
				All []struct {
					Type string `json:"type"`
					URL  string `json:"url"`
				} `json:"all"`
				Videos []struct {
					URL string `json:"url"`
				} `json:"videos"`
				Photos []struct {
					URL string `json:"url"`
				} `json:"photos"`
			} `json:"media"`
		} `json:"tweet"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	res := &TwitterMedia{
		Author: resp.Tweet.Author.ScreenName,
		Text:   strings.TrimSpace(resp.Tweet.Text),
	}
	seen := map[string]bool{}
	add := func(u string, isVid bool) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		res.Items = append(res.Items, TwitterMediaItem{URL: u, IsVideo: isVid})
	}
	for _, m := range resp.Tweet.Media.All {
		t := strings.ToLower(m.Type)
		add(m.URL, t == "video" || t == "gif")
	}
	for _, v := range resp.Tweet.Media.Videos {
		add(v.URL, true)
	}
	for _, p := range resp.Tweet.Media.Photos {
		add(p.URL, false)
	}
	if len(res.Items) == 0 {
		return nil, fmt.Errorf("no media found in tweet")
	}
	return res, nil
}

// FetchTwitterMedia fetches photos, videos, or GIFs from a public X/Twitter
// post using the public FxTwitter JSON API (no cookies required).
func FetchTwitterMedia(ctx context.Context, rawURL string) (*TwitterMedia, error) {
	m := tweetStatusRegex.FindStringSubmatch(rawURL)
	if len(m) < 3 {
		return nil, fmt.Errorf("invalid Twitter/X status URL")
	}
	user := m[1]
	if user == "" {
		user = "i"
	}
	statusID := m[2]
	apiURL := fmt.Sprintf("https://api.fxtwitter.com/%s/status/%s", url.PathEscape(user), statusID)
	body, _, err := DownloadHTTPBytes(ctx, apiURL, map[string]string{
		"Accept": "application/json",
	})
	if err != nil {
		return nil, err
	}
	return ParseFxTwitterJSON(body)
}
