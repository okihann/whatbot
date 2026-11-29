package utils

import "testing"

func TestNormalizeVideoQuality(t *testing.T) {
	cases := map[string]string{
		"720p":  "720",
		"480P":  "480",
		"1080":  "1080",
		"best":  "",
		"":      "",
		"ultra": "",
	}
	for in, want := range cases {
		if got := normalizeVideoQuality(in); got != want {
			t.Errorf("normalizeVideoQuality(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInstagramURLAndShortcode(t *testing.T) {
	cases := []struct {
		url  string
		want string
	}{
		{"https://www.instagram.com/reel/C8AbCdEf123/?igsh=xyz", "C8AbCdEf123"},
		{"https://instagram.com/reels/XYZ_98765/", "XYZ_98765"},
		{"https://www.instagram.com/p/B123456789/", "B123456789"},
		{"https://www.instagram.com/someuser/reel/AbC12345/", "AbC12345"},
		{"https://instagr.am/tv/TV123456/", "TV123456"},
	}
	for _, tc := range cases {
		if !IsInstagramURL(tc.url) {
			t.Errorf("IsInstagramURL(%q) = false, want true", tc.url)
		}
		if got := ExtractInstagramShortcode(tc.url); got != tc.want {
			t.Errorf("ExtractInstagramShortcode(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
	if IsInstagramURL("https://youtube.com/watch?v=123") {
		t.Errorf("youtube URL falsely matched IsInstagramURL")
	}
}

func TestParseInstagramGraphQLJSON(t *testing.T) {
	carouselJSON := `{
		"data": {
			"xdt_shortcode_media": {
				"shortcode": "C8Test123",
				"owner": {"username": "creator_id"},
				"edge_media_to_caption": {"edges": [{"node": {"text": "Sunset trip!"}}]},
				"edge_sidecar_to_children": {
					"edges": [
						{"node": {"is_video": false, "display_url": "https://cdn.example/img1.jpg"}},
						{"node": {"is_video": true, "video_url": "https://cdn.example/vid2.mp4", "display_url": "https://cdn.example/thumb2.jpg"}}
					]
				}
			}
		}
	}`
	res, err := ParseInstagramGraphQLJSON([]byte(carouselJSON))
	if err != nil {
		t.Fatalf("ParseInstagramGraphQLJSON: %v", err)
	}
	if res.Author != "creator_id" || res.Caption != "Sunset trip!" {
		t.Fatalf("unexpected meta: author=%q caption=%q", res.Author, res.Caption)
	}
	if len(res.Items) != 2 || res.Items[0].IsVideo || !res.Items[1].IsVideo {
		t.Fatalf("unexpected carousel items: %+v", res.Items)
	}
}

func TestParseInstagramEmbedHTML(t *testing.T) {
	// Embedded JSON video_url with escaped ampersand
	embedReel := `<script>window.__additionalDataLoaded('extra',{"shortcode_media":{"username":"reeluser","video_url":"https:\/\/scontent.cdninstagram.com\/v\/clip.mp4?a=1\u0026b=2"}});</script>`
	res := ParseInstagramEmbedHTML(embedReel)
	if len(res.Items) != 1 || !res.Items[0].IsVideo || res.Items[0].URL != "https://scontent.cdninstagram.com/v/clip.mp4?a=1&b=2" {
		t.Fatalf("embed reel parse failed: %+v", res)
	}

	// Fallback photo embed
	embedImg := `<img class="EmbeddedMediaImage" src="https://scontent.cdninstagram.com/v/photo.jpg?x=1&amp;y=2" />`
	resImg := ParseInstagramEmbedHTML(embedImg)
	if len(resImg.Items) != 1 || resImg.Items[0].IsVideo || resImg.Items[0].URL != "https://scontent.cdninstagram.com/v/photo.jpg?x=1&y=2" {
		t.Fatalf("embed image parse failed: %+v", resImg)
	}

	// OpenGraph proxy fallback
	ogHTML := `<meta property="og:video" content="https://d.ddinstagram.com/videos/123.mp4" />`
	resOG := ParseInstagramEmbedHTML(ogHTML)
	if len(resOG.Items) != 1 || !resOG.Items[0].IsVideo || resOG.Items[0].URL != "https://d.ddinstagram.com/videos/123.mp4" {
		t.Fatalf("OG video parse failed: %+v", resOG)
	}
}

func TestTwitterParsing(t *testing.T) {
	if !IsTwitterURL("https://x.com/user/status/1234567890") || !IsTwitterURL("https://twitter.com/i/status/1234567890") {
		t.Fatalf("expected twitter/x URLs to match")
	}
	sample := `{
		"code": 200,
		"tweet": {
			"text": "Check these out!",
			"author": {"screen_name": "tester"},
			"media": {
				"all": [
					{"type": "video", "url": "https://video.twimg.com/v.mp4"},
					{"type": "photo", "url": "https://pbs.twimg.com/p.jpg"}
				]
			}
		}
	}`
	tw, err := ParseFxTwitterJSON([]byte(sample))
	if err != nil {
		t.Fatalf("ParseFxTwitterJSON: %v", err)
	}
	if tw.Author != "tester" || len(tw.Items) != 2 || !tw.Items[0].IsVideo || tw.Items[1].IsVideo {
		t.Fatalf("unexpected twitter parse: %+v", tw)
	}
}
