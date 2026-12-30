package owner

import (
	"bot/handlers"
	"bot/types"
	"bot/utils"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var statusSplitBusy atomic.Bool

func init() {
	handlers.RegisterCommand(types.Command{
		Name:        "status",
		Description: "Uploads a status (Video/Image/Audio/Docs), optionally splitting long videos (--split[=60]), or deletes a status.",
		Usage:       ".status [--split[=60]] [caption] | .status delete <id>",
		Category:    "owner",
		Execute:     executeStatus,
	})
}

func parseSplitDurationToken(tok string) (int, bool) {
	s := strings.TrimSpace(strings.ToLower(tok))
	s = strings.TrimSuffix(s, "s")
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// parseStatusArgs extracts optional --split / --split=N flags from status
// command arguments and returns the remaining caption text.
func parseStatusArgs(args []string) (caption string, split bool, splitSeconds int) {
	tokens := strings.Fields(strings.Join(args, " "))
	var rest []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		lower := strings.ToLower(tok)
		if lower == "--split" || lower == "-split" {
			split = true
			if i+1 < len(tokens) {
				if sec, ok := parseSplitDurationToken(tokens[i+1]); ok {
					splitSeconds = sec
					i++
				}
			}
			continue
		}
		if strings.HasPrefix(lower, "--split=") || strings.HasPrefix(lower, "-split=") {
			split = true
			val := tok[strings.IndexByte(tok, '=')+1:]
			if sec, ok := parseSplitDurationToken(val); ok {
				splitSeconds = sec
			}
			continue
		}
		rest = append(rest, tok)
	}
	if split {
		splitSeconds = utils.ClampStatusSplitSeconds(splitSeconds)
	}
	return strings.TrimSpace(strings.Join(rest, " ")), split, splitSeconds
}

func formatSplitPartCaption(baseCaption string, partNum, totalParts int) string {
	base := strings.TrimSpace(baseCaption)
	if totalParts <= 1 || base == "" {
		return base
	}
	return fmt.Sprintf("%s (%d/%d)", base, partNum, totalParts)
}

func uploadStatusVideoFile(ctx context.Context, client *whatsmeow.Client, videoPath string) (whatsmeow.UploadResponse, error) {
	f, err := os.Open(videoPath)
	if err != nil {
		return whatsmeow.UploadResponse{}, err
	}
	defer f.Close()
	return client.UploadReader(ctx, f, nil, whatsmeow.MediaVideo)
}

func downloadStatusMediaToFile(ctx context.Context, client *whatsmeow.Client, downloadable whatsmeow.DownloadableMessage, dstPath string) error {
	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	dlErr := client.DownloadToFile(ctx, downloadable, f)
	closeErr := f.Close()
	if dlErr != nil {
		_ = os.Remove(dstPath)
		return dlErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return closeErr
	}
	return nil
}

func postVideoStatus(
	client *whatsmeow.Client,
	chatJID waTypes.JID,
	downloadable whatsmeow.DownloadableMessage,
	fileName string,
	mime string,
	fromDoc bool,
	origSeconds *uint32,
	origThumb []byte,
	gifPlayback *bool,
	caption string,
	split bool,
	splitSeconds int,
) {
	if split {
		if !statusSplitBusy.CompareAndSwap(false, true) {
			utils.SendReply(client, chatJID, "⏳ Another `.status --split` job is already running. Please wait for it to finish before starting a second one.")
			return
		}
		defer statusSplitBusy.Store(false)
		utils.SendReply(client, chatJID, fmt.Sprintf("✂️ Downloading & splitting video into %ds status parts...", splitSeconds))
	} else if fromDoc {
		utils.SendReply(client, chatJID, "Converting video document to status and generating thumbnail...")
	} else {
		utils.SendReply(client, chatJID, "Processing video status...")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()

	tempDir := "temp"
	_ = os.MkdirAll(tempDir, 0755)
	stamp := time.Now().UnixNano()
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileName)))
	if ext == "" || len(ext) > 8 {
		ext = ".mp4"
	}
	srcPath := filepath.Join(tempDir, fmt.Sprintf("status_src_%d%s", stamp, ext))

	// Stream download directly to disk instead of holding large video bytes in Go heap.
	if err := downloadStatusMediaToFile(ctx, client, downloadable, srcPath); err != nil {
		utils.SendReply(client, chatJID, fmt.Sprintf("❌ Failed to download video: %v", err))
		return
	}
	defer os.Remove(srcPath)

	if split {
		splitDir := filepath.Join(tempDir, fmt.Sprintf("status_split_%d", stamp))
		defer os.RemoveAll(splitDir)

		parts, streamCopied, err := utils.SplitVideoForStatusWithMode(srcPath, splitDir, splitSeconds)
		if err != nil {
			utils.SendReply(client, chatJID, fmt.Sprintf("❌ Failed to split video: %v", err))
			return
		}
		// Free the full source file immediately now that parts are on disk.
		_ = os.Remove(srcPath)

		var postedIDs []string
		for idx, partPath := range parts {
			jpegThumb, seconds := utils.ExtractVideoMeta(partPath)
			uploadPath := partPath
			uploaded, upErr := uploadStatusVideoFile(ctx, client, uploadPath)
			if upErr != nil && utils.IsHTTP413Error(upErr) {
				fitPath := partPath + ".fit.mp4"
				if utils.CompressVideoFast(partPath, fitPath, 14, seconds, false) {
					jpegThumb, seconds = utils.ExtractVideoMeta(fitPath)
					uploaded, upErr = uploadStatusVideoFile(ctx, client, fitPath)
					_ = os.Remove(fitPath)
				}
			}
			_ = os.Remove(partPath)
			if upErr != nil {
				utils.SendReply(client, chatJID, fmt.Sprintf("❌ Failed to upload part %d/%d: %v", idx+1, len(parts), upErr))
				return
			}
			partMsg := &waE2E.Message{
				VideoMessage: &waE2E.VideoMessage{
					URL:           proto.String(uploaded.URL),
					DirectPath:    proto.String(uploaded.DirectPath),
					MediaKey:      uploaded.MediaKey,
					Mimetype:      proto.String("video/mp4"),
					FileSHA256:    uploaded.FileSHA256,
					FileEncSHA256: uploaded.FileEncSHA256,
					FileLength:    proto.Uint64(uploaded.FileLength),
					Caption:       proto.String(formatSplitPartCaption(caption, idx+1, len(parts))),
					JPEGThumbnail: jpegThumb,
					Seconds:       proto.Uint32(seconds),
				},
			}
			resp, sendErr := utils.SendStatusBroadcast(ctx, client, partMsg)
			if sendErr != nil {
				utils.SendReply(client, chatJID, fmt.Sprintf("❌ Failed to post part %d/%d (posted %d): %v", idx+1, len(parts), len(postedIDs), sendErr))
				return
			}
			postedIDs = append(postedIDs, resp.ID)
			if idx+1 < len(parts) {
				time.Sleep(1500 * time.Millisecond)
			}
		}

		if len(postedIDs) == 1 {
			utils.SendReply(client, chatJID, fmt.Sprintf("✅ Status successfully posted!\n*ID:* `%s`\n_(To revoke globally, reply with: /status delete %s)_", postedIDs[0], postedIDs[0]))
			return
		}
		modeNote := "transcoded"
		if streamCopied {
			modeNote = "instant stream-copy"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "✅ Video split & posted in *%d parts* (%ds chunks, %s):\n", len(postedIDs), splitSeconds, modeNote)
		for i, id := range postedIDs {
			fmt.Fprintf(&b, "• Part %d: `%s`\n", i+1, id)
		}
		b.WriteString("_(To revoke any part, run: `/status delete <ID>`)_")
		utils.SendReply(client, chatJID, strings.TrimSpace(b.String()))
		return
	}

	outMime := mime
	if outMime == "" {
		outMime = "video/mp4"
	}
	jpegThumb := origThumb
	var seconds uint32
	if origSeconds != nil {
		seconds = *origSeconds
	}

	uploadPath := srcPath
	if fromDoc {
		outMime = "video/mp4"
		mp4Path := srcPath + ".mp4"
		if utils.EnsureWhatsAppStatusMP4(srcPath, mp4Path, mime) {
			defer os.Remove(mp4Path)
			uploadPath = mp4Path
		}
		jpegThumb, seconds = utils.ExtractVideoMeta(uploadPath)
	}

	uploaded, err := uploadStatusVideoFile(ctx, client, uploadPath)
	if err != nil && utils.IsHTTP413Error(err) {
		fitPath := srcPath + ".fit.mp4"
		if utils.CompressVideoFast(uploadPath, fitPath, 14, seconds, false) {
			defer os.Remove(fitPath)
			jpegThumb, seconds = utils.ExtractVideoMeta(fitPath)
			uploaded, err = uploadStatusVideoFile(ctx, client, fitPath)
		}
	}
	if err != nil {
		utils.SendReply(client, chatJID, fmt.Sprintf("❌ Failed to upload video status: %v\n_Tip: For long/large videos, try `.status --split`._", err))
		return
	}

	vid := &waE2E.VideoMessage{
		URL:           proto.String(uploaded.URL),
		DirectPath:    proto.String(uploaded.DirectPath),
		MediaKey:      uploaded.MediaKey,
		Mimetype:      proto.String(outMime),
		FileSHA256:    uploaded.FileSHA256,
		FileEncSHA256: uploaded.FileEncSHA256,
		FileLength:    proto.Uint64(uploaded.FileLength),
		Caption:       proto.String(caption),
		JPEGThumbnail: jpegThumb,
		GifPlayback:   gifPlayback,
	}
	if seconds > 0 {
		vid.Seconds = proto.Uint32(seconds)
	}

	resp, err := utils.SendStatusBroadcast(ctx, client, &waE2E.Message{VideoMessage: vid})
	if err != nil {
		utils.SendReply(client, chatJID, fmt.Sprintf("❌ Failed to send status: %v", err))
		return
	}
	utils.SendReply(client, chatJID, fmt.Sprintf("✅ Status successfully posted!\n*ID:* `%s`\n_(To revoke globally, reply to me with: /status delete %s)_", resp.ID, resp.ID))
}

func executeStatus(client *whatsmeow.Client, msg *events.Message, args []string) {
	fullText := strings.TrimSpace(strings.Join(args, " "))

	if strings.HasPrefix(strings.ToLower(fullText), "delete") {
		// Split the text into separate words to extract the ID
		parts := strings.Fields(fullText)

		if len(parts) < 2 {
			utils.SendReply(client, msg.Info.Chat, "Please provide the status ID to delete. E.g., `/status delete 12345ABC...`")
			return
		}

		statusID := parts[1] // The actual ID is the second word
		statusJID := waTypes.NewJID("status", "broadcast")
		ownJID := client.Store.ID.ToNonAD()

		// Build the exact revocation protocol message
		revokeMsg := client.BuildRevoke(statusJID, ownJID, statusID)

		_, err := utils.SendStatusBroadcast(context.Background(), client, revokeMsg)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to delete status: %v", err))
		} else {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Status `%s` deleted globally!", statusID))
		}
		return
	}

	caption, splitVideo, splitSeconds := parseStatusArgs(args)

	var imgMsg *waE2E.ImageMessage
	var vidMsg *waE2E.VideoMessage
	var audioMsg *waE2E.AudioMessage
	var docMsg *waE2E.DocumentMessage
	var statusMsg *waE2E.Message

	coreMsg := utils.UnwrapMessage(msg.Message)
	if coreMsg.GetImageMessage() != nil {
		imgMsg = coreMsg.GetImageMessage()
	} else if coreMsg.GetVideoMessage() != nil {
		vidMsg = coreMsg.GetVideoMessage()
	} else if coreMsg.GetDocumentMessage() != nil {
		docMsg = coreMsg.GetDocumentMessage()
	} else if ctxInfo := utils.ExtractContextInfo(msg.Message); ctxInfo != nil && ctxInfo.QuotedMessage != nil {
		quoted := utils.UnwrapMessage(ctxInfo.QuotedMessage)
		if quoted.GetImageMessage() != nil {
			imgMsg = quoted.GetImageMessage()
		} else if quoted.GetVideoMessage() != nil {
			vidMsg = quoted.GetVideoMessage()
		} else if quoted.GetAudioMessage() != nil {
			audioMsg = quoted.GetAudioMessage()
		} else if quoted.GetDocumentMessage() != nil {
			docMsg = quoted.GetDocumentMessage()
		}
	}

	if imgMsg != nil {
		utils.SendReply(client, msg.Info.Chat, "Processing image status...")
		data, err := client.Download(context.Background(), imgMsg)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "Failed to download image.")
			return
		}
		uploaded, err := client.Upload(context.Background(), data, whatsmeow.MediaImage)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "Failed to upload image.")
			return
		}

		statusMsg = &waE2E.Message{
			ImageMessage: &waE2E.ImageMessage{
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				Mimetype:      imgMsg.Mimetype,
				FileSHA256:    uploaded.FileSHA256,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileLength:    proto.Uint64(uploaded.FileLength),
				Caption:       proto.String(caption),
			},
		}
	} else if vidMsg != nil {
		postVideoStatus(client, msg.Info.Chat, vidMsg, "video.mp4", vidMsg.GetMimetype(), false, vidMsg.Seconds, vidMsg.JPEGThumbnail, vidMsg.GifPlayback, caption, splitVideo, splitSeconds)
		return
	} else if audioMsg != nil {
		utils.SendReply(client, msg.Info.Chat, "Processing audio status...")
		data, err := client.Download(context.Background(), audioMsg)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "Failed to download audio.")
			return
		}
		uploaded, err := client.Upload(context.Background(), data, whatsmeow.MediaAudio)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "Failed to upload audio.")
			return
		}

		statusMsg = &waE2E.Message{
			AudioMessage: &waE2E.AudioMessage{
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				Mimetype:      audioMsg.Mimetype,
				FileSHA256:    uploaded.FileSHA256,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileLength:    proto.Uint64(uploaded.FileLength),
				Seconds:       audioMsg.Seconds,
				PTT:           proto.Bool(true),
			},
		}
	} else if docMsg != nil {
		mime := docMsg.GetMimetype()

		if utils.IsVideoDocument(mime, docMsg.GetFileName()) {
			postVideoStatus(client, msg.Info.Chat, docMsg, docMsg.GetFileName(), mime, true, nil, nil, nil, caption, splitVideo, splitSeconds)
			return
		} else if strings.HasPrefix(mime, "image/") {
			utils.SendReply(client, msg.Info.Chat, "Converting image document to status...")
			data, err := client.Download(context.Background(), docMsg)
			if err != nil {
				utils.SendReply(client, msg.Info.Chat, "Failed to download document.")
				return
			}

			uploaded, err := client.Upload(context.Background(), data, whatsmeow.MediaImage)
			if err != nil {
				utils.SendReply(client, msg.Info.Chat, "Failed to upload as image status.")
				return
			}

			statusMsg = &waE2E.Message{
				ImageMessage: &waE2E.ImageMessage{
					URL:           proto.String(uploaded.URL),
					DirectPath:    proto.String(uploaded.DirectPath),
					MediaKey:      uploaded.MediaKey,
					Mimetype:      proto.String(mime),
					FileSHA256:    uploaded.FileSHA256,
					FileEncSHA256: uploaded.FileEncSHA256,
					FileLength:    proto.Uint64(uploaded.FileLength),
					Caption:       proto.String(caption),
				},
			}
		} else {
			utils.SendReply(client, msg.Info.Chat, "❌ Unsupported document type. Status must be an image, video, or audio file.")
			return
		}
	} else {
		if caption == "" {
			utils.SendReply(client, msg.Info.Chat, "Please provide text, a media reply, or use `/status delete <id>`.")
			return
		}

		statusMsg = &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text:           proto.String(caption),
				BackgroundArgb: proto.Uint32(0xFF5D5D5D),
			},
		}
	}

	resp, err := utils.SendStatusBroadcast(context.Background(), client, statusMsg)

	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to send status: %v", err))
	} else {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Status successfully posted!\n*ID:* `%s`\n_(To revoke globally, reply to me with: /status delete %s)_", resp.ID, resp.ID))
	}
}
