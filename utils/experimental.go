package utils

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"

	"bot/assets"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// DefaultMaxPerViewerMembers caps pairwise fanout in SendPerViewerGroupMention
// so large groups do not trigger excessive Signal encryptions in one stanza.
const DefaultMaxPerViewerMembers = 60

// BuildStickerReactionMessage constructs a WhatsApp STICKER_ANNOTATION message
// attaching an uploaded WebP sticker as a reaction to parentKey.
func BuildStickerReactionMessage(parentKey *waCommon.MessageKey, uploaded whatsmeow.UploadResponse, isAnimated bool) (*waE2E.Message, error) {
	if parentKey == nil || strings.TrimSpace(parentKey.GetID()) == "" || strings.TrimSpace(parentKey.GetRemoteJID()) == "" {
		return nil, fmt.Errorf("parent message key with remoteJID and ID is required")
	}
	if strings.TrimSpace(uploaded.URL) == "" && strings.TrimSpace(uploaded.DirectPath) == "" {
		return nil, fmt.Errorf("uploaded sticker metadata is empty")
	}

	nowMS := time.Now().UnixMilli()
	return &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{
			DeviceListMetadata:        &waE2E.DeviceListMetadata{},
			DeviceListMetadataVersion: proto.Int32(2),
			MessageSecret:             randomSecret32(),
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  waE2E.MessageAssociation_STICKER_ANNOTATION.Enum(),
				ParentMessageKey: parentKey,
			},
		},
		StickerMessage: &waE2E.StickerMessage{
			URL:               proto.String(uploaded.URL),
			DirectPath:        proto.String(uploaded.DirectPath),
			MediaKey:          uploaded.MediaKey,
			Mimetype:          proto.String("image/webp"),
			FileSHA256:        uploaded.FileSHA256,
			FileEncSHA256:     uploaded.FileEncSHA256,
			FileLength:        proto.Uint64(uploaded.FileLength),
			MediaKeyTimestamp: proto.Int64(nowMS / 1000),
			StickerSentTS:     proto.Int64(nowMS),
			Width:             proto.Uint32(512),
			Height:            proto.Uint32(512),
			IsAnimated:        proto.Bool(isAnimated),
		},
	}, nil
}

// SendStickerReaction uploads webpData and sends it as a native WhatsApp
// sticker reaction (MessageAssociation_STICKER_ANNOTATION) on parentKey.
func SendStickerReaction(
	ctx context.Context,
	client *whatsmeow.Client,
	chatJID waTypes.JID,
	parentKey *waCommon.MessageKey,
	webpData []byte,
	isAnimated bool,
) (whatsmeow.SendResponse, error) {
	if client == nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("nil whatsmeow client")
	}
	if len(webpData) == 0 {
		return whatsmeow.SendResponse{}, fmt.Errorf("empty sticker webp data")
	}

	uploaded, err := client.Upload(ctx, webpData, whatsmeow.MediaImage)
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("upload reaction sticker: %w", err)
	}
	msg, err := BuildStickerReactionMessage(parentKey, uploaded, isAnimated)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	return client.SendMessage(ctx, chatJID, msg)
}

// RenderBadgeStickerWebP creates a crisp 512x512 rounded badge sticker WebP
// in pure Go so test sticker reactions work without needing external assets.
func RenderBadgeStickerWebP(label string) ([]byte, error) {
	txt := strings.TrimSpace(label)
	if txt == "" {
		txt = "NOPE!"
	}
	if len(txt) > 16 {
		txt = txt[:16]
	}

	const size = 512
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	// Draw rounded dark-teal sticker badge with emerald border.
	const pad, radius = 36, 96
	bg := color.RGBA{0x11, 0x1b, 0x21, 0xff}
	border := color.RGBA{0x00, 0xa8, 0x84, 0xff}
	innerMin, innerMax := pad, size-pad
	for y := innerMin; y < innerMax; y++ {
		for x := innerMin; x < innerMax; x++ {
			dx, dy := 0, 0
			if x < innerMin+radius {
				dx = innerMin + radius - x
			} else if x >= innerMax-radius {
				dx = x - (innerMax - radius - 1)
			}
			if y < innerMin+radius {
				dy = innerMin + radius - y
			} else if y >= innerMax-radius {
				dy = y - (innerMax - radius - 1)
			}
			dist2 := dx*dx + dy*dy
			if dist2 > radius*radius {
				continue
			}
			onEdge := dist2 > (radius-14)*(radius-14) ||
				x < innerMin+14 || x >= innerMax-14 ||
				y < innerMin+14 || y >= innerMax-14
			if onEdge {
				img.SetRGBA(x, y, border)
			} else {
				img.SetRGBA(x, y, bg)
			}
		}
	}

	fontSize := 92.0
	if len(txt) > 6 {
		fontSize = 68.0
	}
	if len(txt) > 11 {
		fontSize = 52.0
	}
	if face, err := NewFace(assets.FontLiberationSansBold, fontSize); err == nil && face != nil {
		DrawLinesCentered(img, face, []string{txt}, image.Rect(pad+24, pad+24, size-pad-24, size-pad-24), int(fontSize*1.15), color.RGBA{0xe9, 0xed, 0xef, 0xff})
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return ConvertImageToWebP(buf.Bytes(), false, "NopeBot React", "NopeBot")
}

// BuildPerViewerMentionMessage constructs a personalized text message mentioning
// targetJID. Any "@user", "@tag", or "{user}" placeholder in template is replaced
// with "@<targetJID.User>"; if none is present, "@<targetJID.User>" is appended.
func BuildPerViewerMentionMessage(template string, targetJID waTypes.JID) *waE2E.Message {
	clean := targetJID.ToNonAD()
	mentionToken := "@" + clean.User

	text := strings.TrimSpace(template)
	if text == "" {
		text = "Halo @user 🌀"
	}
	replaced := strings.NewReplacer(
		"@user", mentionToken,
		"@USER", mentionToken,
		"@tag", mentionToken,
		"@TAG", mentionToken,
		"{user}", mentionToken,
	).Replace(text)
	if !strings.Contains(replaced, mentionToken) {
		replaced = strings.TrimSpace(replaced) + " " + mentionToken
	}

	return &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(replaced),
			ContextInfo: &waE2E.ContextInfo{
				MentionedJID: []string{clean.String()},
			},
		},
	}
}

// SendPerViewerGroupMention bypasses shared group SenderKey encryption and sends
// a single group <message> stanza containing per-participant pairwise-encrypted
// payloads so each group member sees their own self-mention pill ("beda hp beda tag").
func SendPerViewerGroupMention(
	ctx context.Context,
	client *whatsmeow.Client,
	groupJID waTypes.JID,
	template string,
	maxMembers int,
) (whatsmeow.SendResponse, int, error) {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("client not logged in")
	}
	if groupJID.Server != waTypes.GroupServer {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("per-viewer mention only works in groups")
	}
	if maxMembers <= 0 {
		maxMembers = DefaultMaxPerViewerMembers
	}

	gi, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil || gi == nil {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("get group info: %w", err)
	}
	if len(gi.Participants) == 0 {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("group has no participants")
	}

	useLID := gi.AddressingMode == waTypes.AddressingModeLID
	type memberTarget struct {
		targetJID  waTypes.JID
		mentionJID waTypes.JID
	}

	var members []memberTarget
	seenUser := make(map[string]bool, len(gi.Participants))
	for _, p := range gi.Participants {
		if len(members) >= maxMembers {
			break
		}
		target := p.JID.ToNonAD()
		if useLID && !p.LID.IsEmpty() {
			target = p.LID.ToNonAD()
		}
		if target.IsEmpty() || seenUser[target.String()] {
			continue
		}
		seenUser[target.String()] = true
		members = append(members, memberTarget{
			targetJID:  target,
			mentionJID: target,
		})
	}
	if len(members) == 0 {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("no valid group participants found")
	}

	queryJIDs := make([]waTypes.JID, 0, len(members))
	for _, m := range members {
		queryJIDs = append(queryJIDs, m.targetJID)
	}

	allRawDevices, err := client.GetUserDevices(ctx, queryJIDs)
	if err != nil {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("get member devices: %w", err)
	}

	devicesByUser := make(map[string][]waTypes.JID, len(members))
	for _, d := range allRawDevices {
		if isHostedStatusDevice(d) {
			continue
		}
		key := d.ToNonAD().String()
		devicesByUser[key] = append(devicesByUser[key], d)
	}

	internals := client.DangerousInternals()
	ownID := internals.GetOwnID()
	ownLID := internals.GetOwnLID()
	msgID := client.GenerateMessageID()
	var participantNodes []waBinary.Node
	var allEncryptedDevices []waTypes.JID
	includeIdentity := false
	personalizedCount := 0

	for _, m := range members {
		devs := devicesByUser[m.targetJID.String()]
		if len(devs) == 0 {
			// Fallback to primary device 0 if usync omitted it.
			devs = []waTypes.JID{{User: m.targetJID.User, Device: 0, Server: m.targetJID.Server}}
		}
		isSelf := (ownID.User != "" && m.targetJID.User == ownID.User) ||
			(ownLID.User != "" && m.targetJID.User == ownLID.User)
		if isSelf {
			hasPrimary := false
			for _, d := range devs {
				if d.Device == 0 {
					hasPrimary = true
					break
				}
			}
			if !hasPrimary {
				devs = append(devs, waTypes.JID{User: m.targetJID.User, Device: 0, Server: m.targetJID.Server})
			}
		}

		personalMsg := BuildPerViewerMentionMessage(template, m.mentionJID)
		plaintext, mErr := proto.Marshal(personalMsg)
		if mErr != nil {
			continue
		}

		nodes, incID, encErr := internals.EncryptMessageForDevices(ctx, devs, msgID, plaintext, nil, waBinary.Attrs{})
		if encErr != nil || len(nodes) == 0 {
			continue
		}
		if incID {
			includeIdentity = true
		}
		participantNodes = append(participantNodes, nodes...)
		allEncryptedDevices = append(allEncryptedDevices, devs...)
		personalizedCount++
	}

	if len(participantNodes) == 0 {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("failed to encrypt pairwise payloads for group members")
	}

	attrs := waBinary.Attrs{
		"id":    msgID,
		"type":  "text",
		"to":    groupJID.ToNonAD(),
		"phash": statusParticipantListHashV2(allEncryptedDevices),
	}
	if useLID {
		attrs["addressing_mode"] = string(waTypes.AddressingModeLID)
	}

	content := []waBinary.Node{{
		Tag:     "participants",
		Content: participantNodes,
	}}
	if includeIdentity {
		content = append(content, internals.MakeDeviceIdentityNode())
	}

	stanza := waBinary.Node{
		Tag:     "message",
		Attrs:   attrs,
		Content: content,
	}

	respChan := internals.WaitResponse(msgID)
	if _, err := internals.SendNodeAndGetData(ctx, stanza); err != nil {
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("send per-viewer group stanza: %w", err)
	}

	var respNode *waBinary.Node
	select {
	case respNode = <-respChan:
	case <-time.After(30 * time.Second):
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, 0, whatsmeow.ErrMessageTimedOut
	case <-ctx.Done():
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, 0, ctx.Err()
	}

	ag := respNode.AttrGetter()
	resp := whatsmeow.SendResponse{
		ID:        msgID,
		Timestamp: ag.UnixTime("t"),
		ServerID:  waTypes.MessageServerID(ag.OptionalInt("server_id")),
	}
	if errCode := ag.Int("error"); errCode != 0 {
		return resp, personalizedCount, fmt.Errorf("%w %d", whatsmeow.ErrServerReturnedError, errCode)
	}
	return resp, personalizedCount, nil
}
