package downloader

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bot/handlers"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

const inlineVideoLimitBytes = 16 * 1024 * 1024

func init() {
	cmds := []types.Command{
		// Social / Video Downloaders (powered by specialized APIs + yt-dlp + WhatsApp H.264 MP4 pipeline)
		{Name: "downloader", Category: "media", Description: "Universal media downloader for TikTok, IG, FB, Twitter/X, YouTube, CapCut, etc.", Usage: ".downloader <url>", Execute: cmdGenericYtDlp("Media")},
		{Name: "instagram", Aliases: []string{"ig", "igdl", "igreel", "igreels"}, Category: "media", Description: "Download Instagram Reels, Videos, Photos, and Carousels.", Usage: ".instagram <url>", Execute: cmdInstagram},
		{Name: "facebook", Aliases: []string{"fb", "fbdl"}, Category: "media", Description: "Download Facebook videos/reels.", Usage: ".facebook <url>", Execute: cmdGenericYtDlp("Facebook")},
		{Name: "twitter", Aliases: []string{"x", "twdl", "xdl", "twitterdl"}, Category: "media", Description: "Download Twitter/X videos, GIFs, and photos.", Usage: ".twitter <url>", Execute: cmdTwitter},
		{Name: "threads", Aliases: []string{"threadsdl"}, Category: "media", Description: "Download Threads videos.", Usage: ".threads <url>", Execute: cmdGenericYtDlp("Threads")},
		{Name: "douyin", Category: "media", Description: "Download Douyin videos.", Usage: ".douyin <url>", Execute: cmdGenericYtDlp("Douyin")},
		{Name: "capcut", Category: "media", Description: "Download CapCut template videos.", Usage: ".capcut <url>", Execute: cmdGenericYtDlp("CapCut")},
		{Name: "xiaohongshu", Aliases: []string{"xhs"}, Category: "media", Description: "Download Xiaohongshu (RedNote) videos.", Usage: ".xiaohongshu <url>", Execute: cmdGenericYtDlp("Xiaohongshu")},
		{Name: "pixiv", Category: "media", Description: "Fetch Pixiv artwork info/preview by ID or URL.", Usage: ".pixiv <id|url>", Execute: cmdPixiv},
		{Name: "pinterestdownloader", Aliases: []string{"pinterestvideo", "pindl"}, Category: "media", Description: "Download Pinterest video/photo pin via URL.", Usage: ".pinterestvideo <url>", Execute: cmdPinterestDL},

		// File host / paste / Minecraft tools
		{Name: "mediafire", Category: "media", Description: "Download file from a public MediaFire link.", Usage: ".mediafire <url>", Execute: cmdMediaFire},
		{Name: "gdrive", Category: "media", Description: "Download file from a public Google Drive link.", Usage: ".gdrive <url>", Execute: cmdGDrive},
		{Name: "pixeldrain", Category: "media", Description: "Download file from a PixelDrain link or ID.", Usage: ".pixeldrain <url|id>", Execute: cmdPixelDrain},
		{Name: "gofile", Category: "media", Description: "Inspect or fetch public Gofile link.", Usage: ".gofile <url>", Execute: cmdGofile},
		{Name: "pastebin", Category: "media", Description: "Fetch raw text from a Pastebin URL or ID.", Usage: ".pastebin <url|id>", Execute: cmdPastebin},
		{Name: "gist", Category: "media", Description: "Fetch files from a GitHub Gist URL or ID.", Usage: ".gist <url|id>", Execute: cmdGist},
		{Name: "minecraft", Category: "media", Description: "Check Minecraft server status or player skin. Usage: .minecraft <server_ip|skin username>", Execute: cmdMinecraft},

		// YouTube & Music extensions
		{Name: "youtube", Aliases: []string{"ytdl"}, Category: "media", Description: "Download YouTube video. Usage: .youtube <url|query>", Execute: cmdYouTubeVideo},
		{Name: "ytsearch", Aliases: []string{"ytmusicsearch"}, Category: "media", Description: "Search YouTube / YouTube Music tracks.", Usage: ".ytsearch <query>", Execute: cmdYtSearch},
		{Name: "ytthumb", Category: "media", Description: "Download HD thumbnail of a YouTube video.", Usage: ".ytthumb <url>", Execute: cmdYtThumb},
		{Name: "ytclip", Category: "media", Description: "Clip a YouTube video segment. Usage: .ytclip <url> <start_sec> <end_sec>", Execute: cmdYtClip},
		{Name: "ytsub", Category: "media", Description: "Fetch YouTube subtitles/transcript.", Usage: ".ytsub <url>", Execute: cmdYtSub},
		{Name: "ytmusic", Aliases: []string{"play2", "playdownloader", "album"}, Category: "media", Description: "Search and download music track as MP3.", Usage: ".ytmusic <song name or URL>", Execute: cmdMusicPlay},
		{Name: "spotify", Category: "media", Description: "Resolve a Spotify track URL/query and download matching audio.", Usage: ".spotify <spotify_url or song>", Execute: cmdSpotify},
	}
	for _, c := range cmds {
		handlers.RegisterCommand(c)
	}
}

func extractURLFromArgsOrQuote(msg *events.Message, args []string) string {
	rawURL := utils.ExtractURL(strings.Join(args, " "))
	if rawURL == "" {
		if q := utils.ExtractQuotedOrOwnMessage(msg); q != nil {
			rawURL = utils.ExtractURL(utils.GetTextFromMessage(q))
		}
	}
	return rawURL
}

func sendDownloadedVideoFile(ctx context.Context, client *whatsmeow.Client, msg *events.Message, filePath, caption, baseName string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	if len(data) <= inlineVideoLimitBytes {
		thumb, secs := utils.ExtractVideoMeta(filePath)
		_, err = utils.SendVideoData(ctx, client, msg.Info.Chat, data, caption, secs, thumb)
		return err
	}
	fileName := utils.SanitizeFilename(baseName) + ".mp4"
	_, err = utils.SendDocumentData(ctx, client, msg.Info.Chat, data, "video/mp4", fileName, caption)
	return err
}

func downloadAndSendDirectVideo(ctx context.Context, client *whatsmeow.Client, msg *events.Message, videoURL, referer, caption, baseName string) error {
	headers := map[string]string{}
	if referer != "" {
		headers["Referer"] = referer
	}
	rawBytes, _, err := utils.DownloadHTTPBytes(ctx, videoURL, headers)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "nopebot-dvid-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	rawPath := filepath.Join(tmpDir, "raw.mp4")
	outPath := filepath.Join(tmpDir, "ready.mp4")
	if err := os.WriteFile(rawPath, rawBytes, 0600); err != nil {
		return err
	}
	finalPath := rawPath
	if err := utils.EnsureWhatsAppVideo(rawPath, outPath); err == nil {
		finalPath = outPath
	}
	return sendDownloadedVideoFile(ctx, client, msg, finalPath, caption, baseName)
}

func cmdInstagram(client *whatsmeow.Client, msg *events.Message, args []string) {
	rawURL := extractURLFromArgsOrQuote(msg, args)
	if rawURL == "" || !utils.IsInstagramURL(rawURL) {
		utils.SendReply(client, msg.Info.Chat, "📸 Usage: `.igdl <instagram_url>` (supports Reels, Videos, Photos & Carousels)")
		return
	}
	utils.SendReply(client, msg.Info.Chat, "⏳ Downloading Instagram media...")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 1. Try multi-strategy public Instagram extractor (handles Reels, Photos, and Carousels without login).
	if ig, err := utils.FetchInstagramMedia(ctx, rawURL); err == nil && ig != nil && len(ig.Items) > 0 {
		header := "📸 *Instagram Download*"
		if ig.Author != "" {
			header = fmt.Sprintf("📸 *Instagram (@%s)*", ig.Author)
		}
		if ig.Caption != "" {
			header += "\n" + utils.TruncateRunes(ig.Caption, 300, "...")
		}
		sent := 0
		limit := len(ig.Items)
		if limit > 10 {
			limit = 10
		}
		for i := 0; i < limit; i++ {
			item := ig.Items[i]
			capText := ""
			if i == 0 {
				capText = header
			}
			if item.IsVideo {
				if err := downloadAndSendDirectVideo(ctx, client, msg, item.URL, "https://www.instagram.com/", capText, "instagram_"+ig.Shortcode); err == nil {
					sent++
				}
			} else {
				if imgBytes, ct, dlErr := utils.DownloadHTTPBytes(ctx, item.URL, map[string]string{"Referer": "https://www.instagram.com/"}); dlErr == nil && len(imgBytes) > 0 {
					if !strings.HasPrefix(ct, "image/") {
						ct = "image/jpeg"
					}
					if _, sendErr := utils.SendImageData(ctx, client, msg.Info.Chat, imgBytes, ct, capText); sendErr == nil {
						sent++
					}
				}
			}
		}
		if sent > 0 {
			return
		}
	}

	// 2. Fallback to yt-dlp (supports cookies.txt and video Reels).
	downloadWithYtDlp(client, msg, rawURL, "Instagram")
}

func cmdTwitter(client *whatsmeow.Client, msg *events.Message, args []string) {
	rawURL := extractURLFromArgsOrQuote(msg, args)
	if rawURL == "" || !utils.IsTwitterURL(rawURL) {
		utils.SendReply(client, msg.Info.Chat, "🐦 Usage: `.twitter <tweet_url>` (supports videos, GIFs & photos)")
		return
	}
	utils.SendReply(client, msg.Info.Chat, "⏳ Downloading Twitter/X media...")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if tw, err := utils.FetchTwitterMedia(ctx, rawURL); err == nil && tw != nil && len(tw.Items) > 0 {
		header := "🐦 *Twitter/X Download*"
		if tw.Author != "" {
			header = fmt.Sprintf("🐦 *@%s*", tw.Author)
		}
		if tw.Text != "" {
			header += "\n" + utils.TruncateRunes(tw.Text, 300, "...")
		}
		sent := 0
		for i, item := range tw.Items {
			if i >= 10 {
				break
			}
			capText := ""
			if i == 0 {
				capText = header
			}
			if item.IsVideo {
				if err := downloadAndSendDirectVideo(ctx, client, msg, item.URL, "", capText, "twitter_video"); err == nil {
					sent++
				}
			} else {
				if imgBytes, ct, dlErr := utils.DownloadHTTPBytes(ctx, item.URL, nil); dlErr == nil && len(imgBytes) > 0 {
					if !strings.HasPrefix(ct, "image/") {
						ct = "image/jpeg"
					}
					if _, sendErr := utils.SendImageData(ctx, client, msg.Info.Chat, imgBytes, ct, capText); sendErr == nil {
						sent++
					}
				}
			}
		}
		if sent > 0 {
			return
		}
	}

	downloadWithYtDlp(client, msg, rawURL, "Twitter/X")
}

func cmdPinterestDL(client *whatsmeow.Client, msg *events.Message, args []string) {
	rawURL := extractURLFromArgsOrQuote(msg, args)
	if rawURL == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.pindl <pinterest_url>`")
		return
	}
	if cmd, ok := handlers.Commands["pinterest"]; ok {
		cmd.Execute(client, msg, []string{rawURL})
		return
	}
	downloadWithYtDlp(client, msg, rawURL, "Pinterest")
}

func cmdGenericYtDlp(label string) func(*whatsmeow.Client, *events.Message, []string) {
	return func(client *whatsmeow.Client, msg *events.Message, args []string) {
		rawURL := extractURLFromArgsOrQuote(msg, args)
		if rawURL == "" {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("Usage: reply to or pass a %s URL.", label))
			return
		}
		if utils.IsInstagramURL(rawURL) {
			cmdInstagram(client, msg, []string{rawURL})
			return
		}
		if utils.IsTwitterURL(rawURL) {
			cmdTwitter(client, msg, []string{rawURL})
			return
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⏳ Downloading %s media...", label))
		downloadWithYtDlp(client, msg, rawURL, label)
	}
}

func downloadWithYtDlp(client *whatsmeow.Client, msg *events.Message, rawURL, label string) {
	tmpDir, err := os.MkdirTemp("", "nopebot-dl-*")
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Temp dir error: "+err.Error())
		return
	}
	defer os.RemoveAll(tmpDir)

	outReady := filepath.Join(tmpDir, "video.mp4")
	if err := utils.DownloadVideo(rawURL, outReady, "720"); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ %s download failed: %v", label, err))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := sendDownloadedVideoFile(ctx, client, msg, outReady, fmt.Sprintf("✅ %s Download", label), label); err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Upload to WhatsApp failed: "+err.Error())
	}
}

func cmdPixiv(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	re := regexp.MustCompile(`\d{5,}`)
	id := re.FindString(raw)
	if id == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.pixiv <illust_id or URL>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	candidates := []string{
		fmt.Sprintf("https://pixiv.re/%s.jpg", id),
		fmt.Sprintf("https://pixiv.re/%s-1.jpg", id),
		fmt.Sprintf("https://pixiv.nl/%s.jpg", id),
		fmt.Sprintf("https://pixiv.cat/%s.jpg", id),
	}
	for _, imgURL := range candidates {
		if data, ct, err := utils.DownloadHTTPBytes(ctx, imgURL, nil); err == nil && strings.HasPrefix(ct, "image/") && len(data) > 500 {
			_, _ = utils.SendImageData(ctx, client, msg.Info.Chat, data, ct, fmt.Sprintf("🎨 Pixiv #%s", id))
			return
		}
	}
	utils.SendReply(client, msg.Info.Chat, "❌ Could not fetch Pixiv artwork `"+id+"`.")
}

func cmdMediaFire(client *whatsmeow.Client, msg *events.Message, args []string) {
	rawURL := extractURLFromArgsOrQuote(msg, args)
	if rawURL == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.mediafire <url>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	htmlBytes, _, err := utils.DownloadHTTPBytes(ctx, rawURL, nil)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Failed to fetch MediaFire page: "+err.Error())
		return
	}
	htmlStr := string(htmlBytes)
	var dlURL string
	// MediaFire sometimes obfuscates the download button URL in base64 data-scrambled-url.
	if sm := regexp.MustCompile(`data-scrambled-url="([^"]+)"`).FindStringSubmatch(htmlStr); len(sm) >= 2 {
		if dec, decErr := base64.StdEncoding.DecodeString(sm[1]); decErr == nil && strings.HasPrefix(string(dec), "http") {
			dlURL = string(dec)
		}
	}
	if dlURL == "" {
		re := regexp.MustCompile(`https?://download\d*\.mediafire\.com/[^"'\s<>]+`)
		dlURL = re.FindString(htmlStr)
	}
	if dlURL == "" {
		utils.SendReply(client, msg.Info.Chat, "❌ Could not extract direct download link from MediaFire.")
		return
	}
	data, ct, err := utils.DownloadHTTPBytes(ctx, dlURL, nil)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ File download failed: "+err.Error())
		return
	}
	name := utils.SanitizeFilename(filepath.Base(strings.Split(dlURL, "?")[0]))
	_, _ = utils.SendDocumentData(ctx, client, msg.Info.Chat, data, ct, name, "📦 MediaFire: "+name)
}

func cmdGDrive(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	re := regexp.MustCompile(`(?:/d/|id=)([a-zA-Z0-9_-]{20,})`)
	m := re.FindStringSubmatch(raw)
	if len(m) < 2 {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.gdrive <public_google_drive_link>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	candidates := []string{
		"https://drive.usercontent.google.com/download?id=" + m[1] + "&export=download&confirm=t",
		"https://drive.google.com/uc?export=download&confirm=t&id=" + m[1],
	}
	for _, dlURL := range candidates {
		data, ct, err := utils.DownloadHTTPBytes(ctx, dlURL, nil)
		if err == nil && !strings.Contains(ct, "text/html") && len(data) > 0 {
			_, _ = utils.SendDocumentData(ctx, client, msg.Info.Chat, data, ct, "gdrive_"+m[1], "☁️ Google Drive File")
			return
		}
	}
	utils.SendReply(client, msg.Info.Chat, "⚠️ File is either private or too large for direct GDrive download.\nDirect link: https://drive.google.com/uc?export=download&id="+m[1])
}

func cmdPixelDrain(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	id := raw
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		id = raw[idx+1:]
	}
	id = strings.Split(id, "?")[0]
	if id == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.pixeldrain <url|id>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var info struct {
		Name string `json:"name"`
		Mime string `json:"mime_type"`
	}
	_ = utils.HTTPGetJSON(ctx, "https://pixeldrain.com/api/file/"+id+"/info", nil, &info)
	data, ct, err := utils.DownloadHTTPBytes(ctx, "https://pixeldrain.com/api/file/"+id, nil)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ PixelDrain download failed: "+err.Error())
		return
	}
	name := utils.SanitizeFilename(info.Name)
	if name == "media" {
		name = "pixeldrain_" + id
	}
	_, _ = utils.SendDocumentData(ctx, client, msg.Info.Chat, data, ct, name, "📦 PixelDrain: "+name)
}

func cmdGofile(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	if raw == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.gofile <url>`")
		return
	}
	id := raw
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		id = raw[idx+1:]
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("📂 *Gofile Folder:* `%s`\nOpen: https://gofile.io/d/%s", id, id))
}

func cmdPastebin(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	id := raw
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		id = raw[idx+1:]
	}
	if id == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.pastebin <url|id>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, _, err := utils.DownloadHTTPBytes(ctx, "https://pastebin.com/raw/"+id, nil)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Pastebin fetch failed: "+err.Error())
		return
	}
	txt := utils.TruncateRunes(string(data), 3500, "\n...(truncated)")
	utils.SendReply(client, msg.Info.Chat, "📋 *Pastebin (`"+id+"`):*\n```\n"+txt+"\n```")
}

func cmdGist(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	id := raw
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		id = raw[idx+1:]
	}
	if id == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.gist <url|id>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp struct {
		Description string `json:"description"`
		Files       map[string]struct {
			Filename string `json:"filename"`
			Content  string `json:"content"`
		} `json:"files"`
	}
	if err := utils.HTTPGetJSON(ctx, "https://api.github.com/gists/"+id, nil, &resp); err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Gist fetch failed: "+err.Error())
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🐙 *GitHub Gist:* %s\n\n", resp.Description)
	for _, f := range resp.Files {
		content := utils.TruncateRunes(f.Content, 1500, "\n...(truncated)")
		fmt.Fprintf(&b, "*%s*\n```\n%s\n```\n", f.Filename, content)
		if b.Len() > 3500 {
			break
		}
	}
	utils.SendReply(client, msg.Info.Chat, strings.TrimSpace(b.String()))
}

func cmdMinecraft(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	if raw == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.minecraft <server_ip>` or `.minecraft skin <username>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fields := strings.Fields(raw)
	if len(fields) >= 2 && strings.EqualFold(fields[0], "skin") {
		user := fields[1]
		data, ct, err := utils.DownloadHTTPBytes(ctx, "https://mc-heads.net/body/"+url.PathEscape(user)+"/256", nil)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Could not load skin for `"+user+"`.")
			return
		}
		_, _ = utils.SendImageData(ctx, client, msg.Info.Chat, data, ct, "⛏️ Minecraft Skin: *"+user+"*")
		return
	}
	var status struct {
		Online  bool   `json:"online"`
		Host    string `json:"host"`
		Port    int    `json:"port"`
		Version struct {
			NameClean string `json:"name_clean"`
		} `json:"version"`
		Players struct {
			Online int `json:"online"`
			Max    int `json:"max"`
		} `json:"players"`
		MOTD struct {
			Clean string `json:"clean"`
		} `json:"motd"`
	}
	if err := utils.HTTPGetJSON(ctx, "https://api.mcstatus.io/v2/status/java/"+url.PathEscape(fields[0]), nil, &status); err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Could not query server: "+err.Error())
		return
	}
	if !status.Online {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⛏️ Server `%s` is *OFFLINE*.", fields[0]))
		return
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"⛏️ *Minecraft Server Online*\n• Host: `%s:%d`\n• Version: `%s`\n• Players: `%d/%d`\n• MOTD:\n%s",
		status.Host, status.Port, status.Version.NameClean, status.Players.Online, status.Players.Max, status.MOTD.Clean,
	))
}

func cmdYouTubeVideo(client *whatsmeow.Client, msg *events.Message, args []string) {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.youtube <url or search query>`")
		return
	}
	targetURL := utils.ExtractURL(query)
	if targetURL == "" {
		results, err := utils.SearchYouTube(query, 1)
		if err != nil || len(results) == 0 {
			utils.SendReply(client, msg.Info.Chat, "❌ No YouTube video found for `"+query+"`.")
			return
		}
		targetURL = results[0].URL
	}
	cmdGenericYtDlp("YouTube")(client, msg, []string{targetURL})
}

func cmdYtSearch(client *whatsmeow.Client, msg *events.Message, args []string) {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.ytsearch <query>`")
		return
	}
	results, err := utils.SearchYouTube(query, 8)
	if err != nil || len(results) == 0 {
		utils.SendReply(client, msg.Info.Chat, "❌ No results found.")
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🔎 *YouTube Search: %s*\n\n", query)
	for i, r := range results {
		dur := fmt.Sprintf("%d:%02d", int(r.Duration)/60, int(r.Duration)%60)
		fmt.Fprintf(&b, "%d. *%s* (`%s`)\n   %s\n", i+1, r.Title, dur, r.URL)
	}
	utils.SendReply(client, msg.Info.Chat, strings.TrimSpace(b.String()))
}

func cmdYtThumb(client *whatsmeow.Client, msg *events.Message, args []string) {
	rawURL := utils.ExtractURL(strings.Join(args, " "))
	if rawURL == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.ytthumb <youtube_url>`")
		return
	}
	info, err := utils.GetVideoInfo(rawURL, "best")
	if err != nil || info == nil || info.Thumbnail == "" {
		utils.SendReply(client, msg.Info.Chat, "❌ Could not fetch thumbnail.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	data, ct, err := utils.DownloadHTTPBytes(ctx, info.Thumbnail, nil)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Thumbnail download failed.")
		return
	}
	_, _ = utils.SendImageData(ctx, client, msg.Info.Chat, data, ct, "🖼️ "+info.Title)
}

func cmdYtClip(client *whatsmeow.Client, msg *events.Message, args []string) {
	fields := strings.Fields(strings.Join(args, " "))
	if len(fields) < 3 {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.ytclip <youtube_url> <start_sec> <end_sec>` (e.g. `.ytclip https://youtu.be/... 10 25`)")
		return
	}
	rawURL := utils.ExtractURL(fields[0])
	if rawURL == "" {
		utils.SendReply(client, msg.Info.Chat, "❌ Invalid video URL.")
		return
	}
	startSec, endSec := fields[1], fields[2]
	utils.SendReply(client, msg.Info.Chat, "✂️ Clipping YouTube segment...")
	tmpDir, err := os.MkdirTemp("", "nopebot-ytclip-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(tmpDir)

	fullPath := filepath.Join(tmpDir, "full.mp4")
	if err := utils.DownloadVideo(rawURL, fullPath, "480"); err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Download failed: "+err.Error())
		return
	}
	ffPath, cleanup, err := utils.GetFFmpegPath()
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ FFmpeg unavailable.")
		return
	}
	defer cleanup()

	clipPath := filepath.Join(tmpDir, "clip.mp4")
	cmd := exec.Command(ffPath, "-y", "-ss", startSec, "-to", endSec, "-i", fullPath, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", clipPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Clip failed: %v\n%s", err, string(out)))
		return
	}
	data, _ := os.ReadFile(clipPath)
	thumb, secs := utils.ExtractVideoMeta(clipPath)
	_, _ = utils.SendVideoData(context.Background(), client, msg.Info.Chat, data, fmt.Sprintf("✂️ Clip %ss-%ss", startSec, endSec), secs, thumb)
}

func cmdYtSub(client *whatsmeow.Client, msg *events.Message, args []string) {
	rawURL := extractURLFromArgsOrQuote(msg, args)
	if rawURL == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.ytsub <youtube_url>`")
		return
	}
	ytPath, cleanup, err := utils.GetYtDlpPath()
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ yt-dlp unavailable.")
		return
	}
	defer cleanup()
	tmpDir, err := os.MkdirTemp("", "nopebot-ytsub-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(tmpDir)

	ytArgs := append(utils.BaseYtDlpArgs(),
		"--skip-download", "--write-auto-sub", "--write-sub",
		"--sub-lang", "en,id", "--convert-subs", "srt",
		"-o", filepath.Join(tmpDir, "sub.%(ext)s"),
	)
	if ffPath, ffClean, ffErr := utils.GetFFmpegPath(); ffErr == nil {
		defer ffClean()
		ytArgs = append(ytArgs, "--ffmpeg-location", filepath.Dir(ffPath))
	}
	ytArgs = append(ytArgs, "--", rawURL)

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, ytPath, ytArgs...).Run()

	entries, _ := os.ReadDir(tmpDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".srt") || strings.HasSuffix(e.Name(), ".vtt") {
			data, _ := os.ReadFile(filepath.Join(tmpDir, e.Name()))
			_, _ = utils.SendDocumentData(context.Background(), client, msg.Info.Chat, data, "text/plain", e.Name(), "📝 Subtitles: "+e.Name())
			return
		}
	}
	utils.SendReply(client, msg.Info.Chat, "❌ No subtitles available for this video.")
}

func cmdMusicPlay(client *whatsmeow.Client, msg *events.Message, args []string) {
	query := strings.TrimSpace(strings.Join(args, " "))
	if query == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.ytmusic <song name or URL>`")
		return
	}
	targetURL := utils.ExtractURL(query)
	title := query
	if targetURL == "" {
		results, err := utils.SearchYouTube(query+" audio", 1)
		if err != nil || len(results) == 0 {
			utils.SendReply(client, msg.Info.Chat, "❌ No track found for `"+query+"`.")
			return
		}
		targetURL = results[0].URL
		title = results[0].Title
	}
	utils.SendReply(client, msg.Info.Chat, "🎧 Downloading audio: *"+title+"*...")

	tmpDir, err := os.MkdirTemp("", "nopebot-music-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(tmpDir)

	outMP3 := filepath.Join(tmpDir, "track.mp3")
	if err := utils.DownloadAudioMP3(targetURL, outMP3); err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Audio download failed: "+err.Error())
		return
	}
	data, err := os.ReadFile(outMP3)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Failed to read MP3.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _ = utils.SendAudioData(ctx, client, msg.Info.Chat, data, "audio/mpeg", 0, false)
}

func cmdSpotify(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	if raw == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.spotify <spotify_url or song name>`")
		return
	}
	searchQuery := raw
	if spURL := utils.ExtractURL(raw); spURL != "" && strings.Contains(spURL, "spotify.com") {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var oembed struct {
			Title string `json:"title"`
		}
		if err := utils.HTTPGetJSON(ctx, "https://open.spotify.com/oembed?url="+url.QueryEscape(spURL), nil, &oembed); err == nil && oembed.Title != "" {
			searchQuery = oembed.Title
		} else {
			// Fallback parse JSON-LD/title
			if page, _, err := utils.DownloadHTTPBytes(ctx, spURL, nil); err == nil {
				var m map[string]any
				_ = json.Unmarshal(page, &m)
				re := regexp.MustCompile(`<title>([^<]+)</title>`)
				if sm := re.FindSubmatch(page); len(sm) >= 2 {
					searchQuery = strings.TrimSuffix(string(sm[1]), " | Spotify")
				}
			}
		}
	}
	cmdMusicPlay(client, msg, []string{searchQuery})
}
