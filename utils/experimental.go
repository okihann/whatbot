package utils

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"

	"bot/assets"

	"go.mau.fi/libsignal/groups"
	"go.mau.fi/libsignal/groups/state/record"
	"go.mau.fi/libsignal/protocol"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	wmStore "go.mau.fi/whatsmeow/store"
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

type ephemeralSenderKeyStore struct {
	keys map[string]*record.SenderKey
}

func (s *ephemeralSenderKeyStore) StoreSenderKey(_ context.Context, name *protocol.SenderKeyName, keyRecord *record.SenderKey) error {
	if s.keys == nil {
		s.keys = make(map[string]*record.SenderKey)
	}
	s.keys[name.GroupID()+":"+name.Sender().String()] = keyRecord
	return nil
}

func (s *ephemeralSenderKeyStore) LoadSenderKey(_ context.Context, name *protocol.SenderKeyName) (*record.SenderKey, error) {
	if rec, ok := s.keys[name.GroupID()+":"+name.Sender().String()]; ok && rec != nil {
		return rec, nil
	}
	return record.NewSenderKey(wmStore.SignalProtobufSerializer.SenderKeyRecord, wmStore.SignalProtobufSerializer.SenderKeyState), nil
}

func padSignalPlaintext(plaintext []byte) []byte {
	var b [1]byte
	_, _ = rand.Read(b[:])
	padLen := int(b[0] & 0x0f)
	if padLen == 0 {
		padLen = 0x0f
	}
	out := make([]byte, len(plaintext)+padLen)
	copy(out, plaintext)
	for i := len(plaintext); i < len(out); i++ {
		out[i] = byte(padLen)
	}
	return out
}

func encryptEphemeralGroupSKMsg(ctx context.Context, groupJID, senderJID waTypes.JID, fallbackText string) ([]byte, error) {
	if strings.TrimSpace(fallbackText) == "" {
		fallbackText = "..."
	}
	fallbackPlain, err := proto.Marshal(&waE2E.Message{
		Conversation: proto.String(fallbackText),
	})
	if err != nil {
		return nil, err
	}
	ephStore := &ephemeralSenderKeyStore{}
	builder := groups.NewGroupSessionBuilder(ephStore, wmStore.SignalProtobufSerializer)
	skName := protocol.NewSenderKeyName(groupJID.ToNonAD().String(), senderJID.SignalAddress())
	if _, err := builder.Create(ctx, skName); err != nil {
		return nil, err
	}
	cipher := groups.NewGroupCipher(builder, skName, ephStore)
	enc, err := cipher.Encrypt(ctx, padSignalPlaintext(fallbackPlain))
	if err != nil {
		return nil, err
	}
	return enc.SignedSerialize(), nil
}

// SendPerViewerGroupMention sends a schema-valid group <message> stanza with
// per-participant pairwise-encrypted payloads inside <participants> plus an
// ephemeral <enc v="2" type="skmsg"> so WhatsApp's server accepts the stanza
// without error 479 and each member sees their own self-mention pill.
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

	var allParticipantJIDs []waTypes.JID
	var members []memberTarget
	seenUser := make(map[string]bool, len(gi.Participants))
	for _, p := range gi.Participants {
		var target waTypes.JID
		if useLID {
			if !p.LID.IsEmpty() {
				target = p.LID.ToNonAD()
			} else if p.JID.Server == waTypes.HiddenUserServer {
				target = p.JID.ToNonAD()
			}
		} else {
			if !p.PhoneNumber.IsEmpty() {
				target = p.PhoneNumber.ToNonAD()
			} else if p.JID.Server == waTypes.DefaultUserServer {
				target = p.JID.ToNonAD()
			}
		}
		if target.IsEmpty() || seenUser[target.String()] {
			continue
		}
		seenUser[target.String()] = true
		allParticipantJIDs = append(allParticipantJIDs, target)
		if len(members) < maxMembers {
			members = append(members, memberTarget{
				targetJID:  target,
				mentionJID: target,
			})
		}
	}
	if len(members) == 0 {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("no valid group participants found for addressing mode %s", gi.AddressingMode)
	}

	allRawDevices, err := client.GetUserDevices(ctx, allParticipantJIDs)
	if err != nil {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("get member devices: %w", err)
	}

	var cleanAllDevices []waTypes.JID
	devicesByUser := make(map[string][]waTypes.JID, len(members))
	for _, d := range allRawDevices {
		if isHostedStatusDevice(d) {
			continue
		}
		// Never mix PN and LID devices in one group stanza (causes server error 479).
		if useLID && d.Server != waTypes.HiddenUserServer {
			continue
		}
		if !useLID && d.Server != waTypes.DefaultUserServer {
			continue
		}
		cleanAllDevices = append(cleanAllDevices, d)
		key := d.ToNonAD().String()
		devicesByUser[key] = append(devicesByUser[key], d)
	}
	if len(cleanAllDevices) == 0 {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("no addressable member devices returned by WhatsApp")
	}

	internals := client.DangerousInternals()
	ownSender := internals.GetOwnID()
	if useLID {
		if lid := internals.GetOwnLID(); !lid.IsEmpty() {
			ownSender = lid
		}
	}

	msgID := client.GenerateMessageID()
	skCiphertext, err := encryptEphemeralGroupSKMsg(ctx, groupJID, ownSender, "...")
	if err != nil {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("encrypt ephemeral skmsg: %w", err)
	}

	var participantNodes []waBinary.Node
	includeIdentity := false
	personalizedCount := 0

	for _, m := range members {
		devs := devicesByUser[m.targetJID.String()]
		if len(devs) == 0 {
			continue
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
		personalizedCount++
	}

	if len(participantNodes) == 0 {
		return whatsmeow.SendResponse{}, 0, fmt.Errorf("failed to encrypt pairwise payloads for group members")
	}

	attrs := waBinary.Attrs{
		"id":    msgID,
		"type":  "text",
		"to":    groupJID.ToNonAD(),
		"phash": statusParticipantListHashV2(cleanAllDevices),
	}
	if useLID {
		attrs["addressing_mode"] = string(waTypes.AddressingModeLID)
	} else {
		attrs["addressing_mode"] = string(waTypes.AddressingModePN)
	}

	content := []waBinary.Node{{
		Tag:     "participants",
		Content: participantNodes,
	}}
	if includeIdentity {
		content = append(content, internals.MakeDeviceIdentityNode())
	}
	// WhatsApp's group message validator requires an <enc type="skmsg"> child
	// alongside <participants>; omitting it triggers server error 479.
	content = append(content, waBinary.Node{
		Tag:     "enc",
		Content: skCiphertext,
		Attrs: waBinary.Attrs{
			"v":    "2",
			"type": "skmsg",
		},
	})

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

// BuildGroupWhisperMessage builds the personalized "@<target> <secret>" message
// delivered exclusively to the target's devices in SendGroupPrivateWhisper.
func BuildGroupWhisperMessage(targetJID waTypes.JID, secretText string) *waE2E.Message {
	clean := targetJID.ToNonAD()
	mentionToken := "@" + clean.User
	body := strings.TrimSpace(secretText)
	if body == "" {
		body = "..."
	}
	if !strings.Contains(body, mentionToken) {
		body = mentionToken + " " + body
	}
	return &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(body),
			ContextInfo: &waE2E.ContextInfo{
				MentionedJID: []string{clean.String()},
			},
		},
	}
}

// resolveGroupParticipantTarget matches targetInput (phone digits, LID digits,
// or full JID) against gi.Participants and returns the participant's uniform
// address matching gi.AddressingMode (LID or PN).
func resolveGroupParticipantTarget(gi *waTypes.GroupInfo, targetInput string, useLID bool) (waTypes.JID, bool) {
	if gi == nil {
		return waTypes.EmptyJID, false
	}
	raw := strings.TrimSpace(targetInput)
	raw = strings.TrimPrefix(raw, "@")
	if raw == "" {
		return waTypes.EmptyJID, false
	}
	digits := NormalizeTarget(raw)
	parsedJID, parseErr := waTypes.ParseJID(raw)
	parsedUser := ""
	if parseErr == nil {
		parsedUser = parsedJID.ToNonAD().User
	}

	matches := func(p waTypes.GroupParticipant) bool {
		candidates := []string{
			p.JID.ToNonAD().User,
			p.PhoneNumber.ToNonAD().User,
			p.LID.ToNonAD().User,
		}
		for _, c := range candidates {
			if c == "" {
				continue
			}
			if c == raw || (digits != "" && c == digits) || (parsedUser != "" && c == parsedUser) {
				return true
			}
		}
		return false
	}

	for _, p := range gi.Participants {
		if !matches(p) {
			continue
		}
		if useLID {
			if !p.LID.IsEmpty() {
				return p.LID.ToNonAD(), true
			}
			if p.JID.Server == waTypes.HiddenUserServer {
				return p.JID.ToNonAD(), true
			}
		} else {
			if !p.PhoneNumber.IsEmpty() {
				return p.PhoneNumber.ToNonAD(), true
			}
			if p.JID.Server == waTypes.DefaultUserServer {
				return p.JID.ToNonAD(), true
			}
		}
	}
	return waTypes.EmptyJID, false
}

// SendGroupPrivateWhisper sends a single group <message> stanza where non-target
// members decrypt the shared SenderKey fallback ("...") while only targetInput's
// devices decrypt the private pairwise-encrypted message ("@target <secretText>").
func SendGroupPrivateWhisper(
	ctx context.Context,
	client *whatsmeow.Client,
	groupJID waTypes.JID,
	targetInput string,
	secretText string,
	fallbackText string,
) (whatsmeow.SendResponse, waTypes.JID, error) {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return whatsmeow.SendResponse{}, waTypes.EmptyJID, fmt.Errorf("client not logged in")
	}
	if groupJID.Server != waTypes.GroupServer {
		return whatsmeow.SendResponse{}, waTypes.EmptyJID, fmt.Errorf("private group whisper only works in groups")
	}
	if strings.TrimSpace(secretText) == "" {
		return whatsmeow.SendResponse{}, waTypes.EmptyJID, fmt.Errorf("whisper message text is empty")
	}
	if strings.TrimSpace(fallbackText) == "" {
		fallbackText = "..."
	}

	gi, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil || gi == nil {
		return whatsmeow.SendResponse{}, waTypes.EmptyJID, fmt.Errorf("get group info: %w", err)
	}
	useLID := gi.AddressingMode == waTypes.AddressingModeLID

	targetJID, ok := resolveGroupParticipantTarget(gi, targetInput, useLID)
	if !ok {
		return whatsmeow.SendResponse{}, waTypes.EmptyJID, fmt.Errorf("target %q is not a member of this group", targetInput)
	}

	var allParticipantJIDs []waTypes.JID
	seenUser := make(map[string]bool, len(gi.Participants))
	for _, p := range gi.Participants {
		var addr waTypes.JID
		if useLID {
			if !p.LID.IsEmpty() {
				addr = p.LID.ToNonAD()
			} else if p.JID.Server == waTypes.HiddenUserServer {
				addr = p.JID.ToNonAD()
			}
		} else {
			if !p.PhoneNumber.IsEmpty() {
				addr = p.PhoneNumber.ToNonAD()
			} else if p.JID.Server == waTypes.DefaultUserServer {
				addr = p.JID.ToNonAD()
			}
		}
		if addr.IsEmpty() || seenUser[addr.String()] {
			continue
		}
		seenUser[addr.String()] = true
		allParticipantJIDs = append(allParticipantJIDs, addr)
	}

	allRawDevices, err := client.GetUserDevices(ctx, allParticipantJIDs)
	if err != nil {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("get member devices: %w", err)
	}

	var cleanAllDevices []waTypes.JID
	var targetDevices []waTypes.JID
	var otherDevices []waTypes.JID
	for _, d := range allRawDevices {
		if isHostedStatusDevice(d) {
			continue
		}
		if useLID && d.Server != waTypes.HiddenUserServer {
			continue
		}
		if !useLID && d.Server != waTypes.DefaultUserServer {
			continue
		}
		cleanAllDevices = append(cleanAllDevices, d)
		if d.ToNonAD().String() == targetJID.String() {
			targetDevices = append(targetDevices, d)
		} else {
			otherDevices = append(otherDevices, d)
		}
	}
	if len(targetDevices) == 0 {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("no addressable devices found for target")
	}

	internals := client.DangerousInternals()
	ownSender := internals.GetOwnID()
	if useLID {
		if lid := internals.GetOwnLID(); !lid.IsEmpty() {
			ownSender = lid
		}
	}

	// Encrypt the shared fallback ("...") with the group's real SenderKey so
	// non-targets decrypt "..." cleanly and future group messages stay in sync.
	fallbackPlain, err := proto.Marshal(&waE2E.Message{
		Conversation: proto.String(fallbackText),
	})
	if err != nil {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("marshal fallback: %w", err)
	}
	builder := groups.NewGroupSessionBuilder(client.Store, wmStore.SignalProtobufSerializer)
	skName := protocol.NewSenderKeyName(groupJID.ToNonAD().String(), ownSender.SignalAddress())
	skdm, err := builder.Create(ctx, skName)
	if err != nil {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("create sender key: %w", err)
	}
	skdmPlain, err := proto.Marshal(&waE2E.Message{
		SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
			GroupID:                             proto.String(groupJID.ToNonAD().String()),
			AxolotlSenderKeyDistributionMessage: skdm.Serialize(),
		},
	})
	if err != nil {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("marshal skdm: %w", err)
	}
	cipher := groups.NewGroupCipher(builder, skName, client.Store)
	skEnc, err := cipher.Encrypt(ctx, padSignalPlaintext(fallbackPlain))
	if err != nil {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("encrypt group skmsg: %w", err)
	}
	skCiphertext := skEnc.SignedSerialize()

	secretPlain, err := proto.Marshal(BuildGroupWhisperMessage(targetJID, secretText))
	if err != nil {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("marshal whisper: %w", err)
	}

	msgID := client.GenerateMessageID()
	var participantNodes []waBinary.Node
	includeIdentity := false

	// 1. Target devices get the private whisper text directly in <enc type="msg">.
	tNodes, tIncID, err := internals.EncryptMessageForDevices(ctx, targetDevices, msgID, secretPlain, nil, waBinary.Attrs{})
	if err != nil || len(tNodes) == 0 {
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("encrypt whisper for target: %w", err)
	}
	if tIncID {
		includeIdentity = true
	}
	participantNodes = append(participantNodes, tNodes...)

	// 2. Non-target devices receive normal SKDM so they decrypt "..." from skmsg.
	if len(otherDevices) > 0 {
		oNodes, oIncID, oErr := internals.EncryptMessageForDevices(ctx, otherDevices, msgID, skdmPlain, nil, waBinary.Attrs{})
		if oErr == nil && len(oNodes) > 0 {
			participantNodes = append(participantNodes, oNodes...)
			if oIncID {
				includeIdentity = true
			}
		}
	}

	attrs := waBinary.Attrs{
		"id":    msgID,
		"type":  "text",
		"to":    groupJID.ToNonAD(),
		"phash": statusParticipantListHashV2(cleanAllDevices),
	}
	if useLID {
		attrs["addressing_mode"] = string(waTypes.AddressingModeLID)
	} else {
		attrs["addressing_mode"] = string(waTypes.AddressingModePN)
	}

	content := []waBinary.Node{{
		Tag:     "participants",
		Content: participantNodes,
	}}
	if includeIdentity {
		content = append(content, internals.MakeDeviceIdentityNode())
	}
	content = append(content, waBinary.Node{
		Tag:     "enc",
		Content: skCiphertext,
		Attrs: waBinary.Attrs{
			"v":    "2",
			"type": "skmsg",
		},
	})

	stanza := waBinary.Node{
		Tag:     "message",
		Attrs:   attrs,
		Content: content,
	}

	respChan := internals.WaitResponse(msgID)
	if _, err := internals.SendNodeAndGetData(ctx, stanza); err != nil {
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, targetJID, fmt.Errorf("send whisper stanza: %w", err)
	}

	var respNode *waBinary.Node
	select {
	case respNode = <-respChan:
	case <-time.After(30 * time.Second):
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, targetJID, whatsmeow.ErrMessageTimedOut
	case <-ctx.Done():
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, targetJID, ctx.Err()
	}

	ag := respNode.AttrGetter()
	resp := whatsmeow.SendResponse{
		ID:        msgID,
		Timestamp: ag.UnixTime("t"),
		ServerID:  waTypes.MessageServerID(ag.OptionalInt("server_id")),
	}
	if errCode := ag.Int("error"); errCode != 0 {
		return resp, targetJID, fmt.Errorf("%w %d", whatsmeow.ErrServerReturnedError, errCode)
	}
	return resp, targetJID, nil
}

// NormalizeGroupJID parses a full group JID ("120363...@g.us" or
// "628xxx-1600000000@g.us") or a bare group ID ("120363..." / "628xxx-1600000000")
// into a canonical @g.us JID. When allowShortBareDigits is false, bare numeric
// strings are only treated as group IDs if they match WhatsApp's modern
// 120363... group prefix (>=14 digits) or legacy "<digits>-<digits>" format,
// preventing accidental confusion with normal phone numbers or message text.
func NormalizeGroupJID(raw string, allowShortBareDigits bool) (waTypes.JID, bool) {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "`\"'<>")
	if s == "" {
		return waTypes.EmptyJID, false
	}
	lower := strings.ToLower(s)
	if strings.HasSuffix(lower, "@"+waTypes.GroupServer) {
		parsed, err := waTypes.ParseJID(s)
		if err != nil || parsed.User == "" || parsed.Server != waTypes.GroupServer {
			return waTypes.EmptyJID, false
		}
		return parsed.ToNonAD(), true
	}
	if strings.Contains(s, "@") {
		return waTypes.EmptyJID, false
	}
	// Legacy group JID format: "<creatorPhone>-<unixTimestamp>"
	if strings.Contains(s, "-") {
		parts := strings.Split(s, "-")
		if len(parts) == 2 && isAllDigits(parts[0]) && isAllDigits(parts[1]) && len(parts[0]) >= 6 && len(parts[1]) >= 6 {
			return waTypes.NewJID(s, waTypes.GroupServer), true
		}
		return waTypes.EmptyJID, false
	}
	if !isAllDigits(s) {
		return waTypes.EmptyJID, false
	}
	if allowShortBareDigits && len(s) >= 6 {
		return waTypes.NewJID(s, waTypes.GroupServer), true
	}
	if strings.HasPrefix(s, "120363") && len(s) >= 14 {
		return waTypes.NewJID(s, waTypes.GroupServer), true
	}
	return waTypes.EmptyJID, false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// IsGroupMember reports whether senderPhoneOrJID is currently a participant of groupJID.
func IsGroupMember(ctx context.Context, client *whatsmeow.Client, groupJID waTypes.JID, senderJID, senderAlt waTypes.JID) bool {
	if client == nil || groupJID.Server != waTypes.GroupServer {
		return false
	}
	gi, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil || gi == nil {
		return false
	}
	if _, ok := resolveGroupParticipantTarget(gi, senderJID.ToNonAD().String(), gi.AddressingMode == waTypes.AddressingModeLID); ok {
		return true
	}
	if !senderAlt.IsEmpty() {
		if _, ok := resolveGroupParticipantTarget(gi, senderAlt.ToNonAD().String(), gi.AddressingMode == waTypes.AddressingModeLID); ok {
			return true
		}
	}
	if pn := ResolvePhoneNumber(client, senderJID, senderAlt); pn != "" {
		if _, ok := resolveGroupParticipantTarget(gi, pn, gi.AddressingMode == waTypes.AddressingModeLID); ok {
			return true
		}
	}
	return false
}
