package stickercmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bot/config"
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
		Description: "Convert a video document into an inline full-length chat video. Usage: .doc2vid [--compress|--hd] [caption]",
		Usage:       ".doc2vid [--compress|--hd] [caption]",
		Execute:     cmdDocToVideo,
	})
}

func parseDoc2VidArgs(args []string) (caption string, compress bool, hd bool) {
	tokens := strings.Fields(strings.Join(args, " "))
	var rest []string
	for _, tok := range tokens {
		switch strings.ToLower(tok) {
		case "--compress", "-compress", "--small", "-c":
			compress = true
		case "--hd", "-hd":
			hd = true
		default:
			rest = append(rest, tok)
		}
	}
	return strings.TrimSpace(strings.Join(rest, " ")), compress, hd
}

func isHTTP413Error(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "413") || strings.Contains(s, "payload too large")
}

func fileSizeMB(path string) float64 {
	if info, err := os.Stat(path); err == nil {
		return float64(info.Size()) / (1024 * 1024)
	}
	return 0
}

func cmdDocToVideo(client *whatsmeow.Client, msg *events.Message, args []string) {
	target := utils.ExtractQuotedOrOwnMessage(msg)
	docMsg := target.GetDocumentMessage()
	if docMsg == nil {
		utils.SendReply(client, msg.Info.Chat, "↩️ Reply to a video file/document (or send one with caption `.doc2vid [--compress|--hd] [caption]`).")
		return
	}

	mime := docMsg.GetMimetype()
	fileName := docMsg.GetFileName()
	if !utils.IsVideoDocument(mime, fileName) {
		utils.SendReply(client, msg.Info.Chat, "❌ That document does not look like a video file (supported: `.mp4`, `.mov`, `.mkv`, `.webm`, `.avi`, etc.).")
		return
	}

	caption, compress, hd := parseDoc2VidArgs(args)
	if compress {
		utils.SendReply(client, msg.Info.Chat, "🎞️ Downloading & fast-compressing video document (ultrafast)...")
	} else {
		utils.SendReply(client, msg.Info.Chat, "🎞️ Converting video document to full-length chat video...")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	tempDir := "temp"
	_ = os.MkdirAll(tempDir, 0755)
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileName)))
	if ext == "" || len(ext) > 8 {
		ext = ".bin"
	}
	srcPath := filepath.Join(tempDir, fmt.Sprintf("doc2vid_%d%s", time.Now().UnixNano(), ext))

	// Stream download directly to disk instead of holding large video bytes in RAM.
	srcFile, err := os.Create(srcPath)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to create temp video file: %v", err))
		return
	}
	dlErr := client.DownloadToFile(ctx, docMsg, srcFile)
	_ = srcFile.Close()
	if dlErr != nil {
		_ = os.Remove(srcPath)
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to download video document: %v", dlErr))
		return
	}
	defer os.Remove(srcPath)

	targetMB := 15
	if conf, err := config.LoadConfig(); err == nil && conf != nil && conf.Video.TargetMaxMB >= 5 {
		targetMB = conf.Video.TargetMaxMB
	}

	jpegThumb, seconds := utils.ExtractVideoMeta(srcPath)
	sendPath := srcPath
	outPath := srcPath + ".mp4"
	alreadyCompressed := false

	if compress {
		if utils.CompressVideoFast(srcPath, outPath, targetMB, seconds, hd) {
			defer os.Remove(outPath)
			sendPath = outPath
			alreadyCompressed = true
			jpegThumb, seconds = utils.ExtractVideoMeta(sendPath)
		}
	} else if utils.EnsureWhatsAppStatusMP4(srcPath, outPath, mime) {
		defer os.Remove(outPath)
		sendPath = outPath
		jpegThumb, seconds = utils.ExtractVideoMeta(sendPath)
	}

	_, err = utils.SendVideoFile(ctx, client, msg.Info.Chat, sendPath, caption, seconds, jpegThumb)
	if err == nil {
		return
	}

	// Automatic HTTP 413 recovery: shrink fast with duration-targeted bitrate to fit WhatsApp CDN.
	if isHTTP413Error(err) && !alreadyCompressed {
		origMB := fileSizeMB(sendPath)
		retryMB := targetMB
		if retryMB > 14 {
			retryMB = 14
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⚠️ WhatsApp rejected `%.1f MB` (HTTP 413). Auto-compressing fast (`ultrafast`) to fit ~%d MB...", origMB, retryMB))

		fitPath := srcPath + ".fit.mp4"
		if utils.CompressVideoFast(srcPath, fitPath, retryMB, seconds, false) {
			defer os.Remove(fitPath)
			fitThumb, fitSecs := utils.ExtractVideoMeta(fitPath)
			if _, retryErr := utils.SendVideoFile(ctx, client, msg.Info.Chat, fitPath, caption, fitSecs, fitThumb); retryErr == nil {
				return
			} else {
				err = retryErr
				sendPath = fitPath
			}
		}
	}

	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to send video (%.1f MB): %v", fileSizeMB(sendPath), err))
}
