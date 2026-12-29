package stickercmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bot/handlers"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

func init() {
	handlers.RegisterCommand(types.Command{
		Name:        "doc2vid",
		Aliases:     []string{"doc2video", "doctovid", "doctovideo", "d2v"},
		Category:    "media",
		Description: "Convert a video document into an inline full-length chat video. Usage: .doc2vid [--compress] [caption]",
		Usage:       ".doc2vid [--compress] [caption]",
		Execute:     cmdDocToVideo,
	})
}

func parseDoc2VidArgs(args []string) (caption string, compress bool) {
	tokens := strings.Fields(strings.Join(args, " "))
	var rest []string
	for _, tok := range tokens {
		switch strings.ToLower(tok) {
		case "--compress", "-compress", "--small", "-c":
			compress = true
		default:
			rest = append(rest, tok)
		}
	}
	return strings.TrimSpace(strings.Join(rest, " ")), compress
}

func cmdDocToVideo(client *whatsmeow.Client, msg *events.Message, args []string) {
	target := utils.ExtractQuotedOrOwnMessage(msg)
	docMsg := target.GetDocumentMessage()
	if docMsg == nil {
		utils.SendReply(client, msg.Info.Chat, "↩️ Reply to a video file/document (or send one with caption `.doc2vid [--compress] [caption]`).")
		return
	}

	mime := docMsg.GetMimetype()
	fileName := docMsg.GetFileName()
	if !utils.IsVideoDocument(mime, fileName) {
		utils.SendReply(client, msg.Info.Chat, "❌ That document does not look like a video file (supported: `.mp4`, `.mov`, `.mkv`, `.webm`, `.avi`, etc.).")
		return
	}

	caption, compress := parseDoc2VidArgs(args)
	if compress {
		utils.SendReply(client, msg.Info.Chat, "🎞️ Downloading & compressing video document to playable MP4...")
	} else {
		utils.SendReply(client, msg.Info.Chat, "🎞️ Converting video document to full-length chat video...")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	data, err := client.Download(ctx, docMsg)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to download video document: %v", err))
		return
	}

	tempDir := "temp"
	_ = os.MkdirAll(tempDir, 0755)
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileName)))
	if ext == "" || len(ext) > 8 {
		ext = ".bin"
	}
	srcPath := filepath.Join(tempDir, fmt.Sprintf("doc2vid_%d%s", time.Now().UnixNano(), ext))
	if err := os.WriteFile(srcPath, data, 0644); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to stage video document: %v", err))
		return
	}
	defer os.Remove(srcPath)

	metaPath := srcPath
	outPath := srcPath + ".mp4"
	if compress {
		if utils.CompressVideoForWhatsApp(srcPath, outPath) {
			defer os.Remove(outPath)
			if converted, readErr := os.ReadFile(outPath); readErr == nil && len(converted) > 0 {
				data = converted
				metaPath = outPath
			}
		}
	} else if utils.EnsureWhatsAppStatusMP4(srcPath, outPath, mime) {
		defer os.Remove(outPath)
		if converted, readErr := os.ReadFile(outPath); readErr == nil && len(converted) > 0 {
			data = converted
			metaPath = outPath
		}
	}

	jpegThumb, seconds := utils.ExtractVideoMeta(metaPath)
	if _, err := utils.SendVideoData(ctx, client, msg.Info.Chat, data, caption, seconds, jpegThumb); err != nil {
		sizeMB := float64(len(data)) / (1024 * 1024)
		hint := ""
		if !compress {
			hint = "\n_Tip: Try `.doc2vid --compress` to shrink the file size._"
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to send video (%.1f MB): %v%s", sizeMB, err, hint))
		return
	}
}
