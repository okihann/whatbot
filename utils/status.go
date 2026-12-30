package utils

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"bot/config"
	"go.mau.fi/libsignal/groups"
	"go.mau.fi/libsignal/protocol"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// ApplyStatusReshareable enables WhatsApp's "Allow Reshare" button on status
// updates (Text, Image, Video, Audio) via ContextInfo.FeatureEligibilities.CanBeReshared.
func ApplyStatusReshareable(msg *waE2E.Message) {
	if msg == nil || msg.ProtocolMessage != nil {
		return
	}
	setFlag := func(ci *waE2E.ContextInfo) *waE2E.ContextInfo {
		if ci == nil {
			ci = &waE2E.ContextInfo{}
		}
		if ci.FeatureEligibilities == nil {
			ci.FeatureEligibilities = &waE2E.ContextInfo_FeatureEligibilities{}
		}
		ci.FeatureEligibilities.CanBeReshared = proto.Bool(true)
		return ci
	}
	if msg.ExtendedTextMessage != nil {
		msg.ExtendedTextMessage.ContextInfo = setFlag(msg.ExtendedTextMessage.ContextInfo)
	}
	if msg.ImageMessage != nil {
		msg.ImageMessage.ContextInfo = setFlag(msg.ImageMessage.ContextInfo)
	}
	if msg.VideoMessage != nil {
		msg.VideoMessage.ContextInfo = setFlag(msg.VideoMessage.ContextInfo)
	}
	if msg.AudioMessage != nil {
		msg.AudioMessage.ContextInfo = setFlag(msg.AudioMessage.ContextInfo)
	}
}

// WrapDeviceForStatusBroadcast is kept as a no-op hook for backwards compatibility;
// SendStatusBroadcast now routes status@broadcast natively via LID (whatsmeow PR #1294).
func WrapDeviceForStatusBroadcast(device *store.Device) {}

// ResolveLIDStatusRecipients builds a pure @lid recipient list matching WhatsApp's
// current status@broadcast protocol across ALL 3 privacy modes:
//   - StatusPrivacyTypeContacts ("My Contacts")
//   - StatusPrivacyTypeBlacklist ("My Contacts Except...")
//   - StatusPrivacyTypeWhitelist ("Only Share With...")
func ResolveLIDStatusRecipients(
	ctx context.Context,
	ownLID waTypes.JID,
	priv waTypes.StatusPrivacy,
	contacts map[waTypes.JID]waTypes.ContactInfo,
	lids store.LIDStore,
) ([]waTypes.JID, error) {
	var candidates []waTypes.JID
	if priv.Type == waTypes.StatusPrivacyTypeWhitelist {
		candidates = priv.List
	} else {
		for jid, info := range contacts {
			if len(info.FullName) > 0 {
				candidates = append(candidates, jid)
			}
		}
	}

	// Gather all PN JIDs from candidates and blacklist for a single batch LID lookup.
	pnSeen := make(map[waTypes.JID]struct{})
	var pnList []waTypes.JID
	addPN := func(j waTypes.JID) {
		c := j.ToNonAD()
		if c.Server == waTypes.DefaultUserServer {
			if _, ok := pnSeen[c]; !ok {
				pnSeen[c] = struct{}{}
				pnList = append(pnList, c)
			}
		}
	}
	for _, j := range candidates {
		addPN(j)
	}
	if priv.Type == waTypes.StatusPrivacyTypeBlacklist {
		for _, j := range priv.List {
			addPN(j)
		}
	}

	lidMap := make(map[waTypes.JID]waTypes.JID)
	if lids != nil && len(pnList) > 0 {
		if m, err := lids.GetManyLIDsForPNs(ctx, pnList); err == nil && m != nil {
			lidMap = m
		}
	}

	// Build blacklist matching BOTH PN and LID so excluded contacts can never leak through.
	blacklist := make(map[waTypes.JID]struct{})
	if priv.Type == waTypes.StatusPrivacyTypeBlacklist {
		for _, raw := range priv.List {
			base := raw.ToNonAD()
			blacklist[base] = struct{}{}
			if base.Server == waTypes.DefaultUserServer {
				if mapped, ok := lidMap[base]; ok && !mapped.IsEmpty() {
					blacklist[mapped.ToNonAD()] = struct{}{}
				}
			} else if base.Server == waTypes.HiddenUserServer && lids != nil {
				if pn, err := lids.GetPNForLID(ctx, base); err == nil && !pn.IsEmpty() {
					blacklist[pn.ToNonAD()] = struct{}{}
				}
			}
		}
	}

	// Normalize every eligible recipient to @lid, deduplicated.
	seen := make(map[waTypes.JID]struct{}, len(candidates)+1)
	recipients := make([]waTypes.JID, 0, len(candidates)+1)
	for _, raw := range candidates {
		base := raw.ToNonAD()
		target := base
		if base.Server == waTypes.DefaultUserServer {
			target = lidMap[base].ToNonAD()
		}
		if target.IsEmpty() || target.Server != waTypes.HiddenUserServer {
			continue
		}
		if _, blocked := blacklist[base]; blocked {
			continue
		}
		if _, blocked := blacklist[target]; blocked {
			continue
		}
		if _, dup := seen[target]; !dup {
			seen[target] = struct{}{}
			recipients = append(recipients, target)
		}
	}

	// Always include own LID (required by WhatsApp so the status appears on your own phone).
	ownClean := ownLID.ToNonAD()
	if !ownClean.IsEmpty() && ownClean.Server == waTypes.HiddenUserServer {
		if _, dup := seen[ownClean]; !dup {
			recipients = append(recipients, ownClean)
		}
	}
	return recipients, nil
}

func isHostedStatusDevice(j waTypes.JID) bool {
	return j.Server == waTypes.HostedServer ||
		j.Server == waTypes.HostedLIDServer ||
		j.Device == 99
}

func filterLIDStatusDevices(devices []waTypes.JID) []waTypes.JID {
	return slices.DeleteFunc(slices.Clone(devices), func(j waTypes.JID) bool {
		return j.Server != waTypes.HiddenUserServer || isHostedStatusDevice(j)
	})
}

type statusDeviceKey struct {
	User   string
	Server string
	Device uint16
}

// mergeStatusDevices combines filtered contact LID devices with all of the
// sender's own devices projected onto ownLID.
//
// WhatsApp's usync device query frequently returns empty or PN-only entries
// when querying your own @lid directly, causing the user's primary phone
// (ownLID:0@lid) to be omitted from <participants> so companion-posted statuses
// never appear under "My Status". Projecting own devices (fetched via own PN)
// onto ownLID and unconditionally guaranteeing primary device 0 ensures the
// status always appears on the owner's phone and other linked devices.
func mergeStatusDevices(contactRawDevices, ownRawDevices []waTypes.JID, ownLID waTypes.JID) (allDevices []waTypes.JID, ownTargetDeviceIDs []uint16) {
	seen := make(map[statusDeviceKey]struct{}, len(contactRawDevices)+len(ownRawDevices)+2)
	add := func(j waTypes.JID) {
		if j.User == "" || j.Server != waTypes.HiddenUserServer || isHostedStatusDevice(j) {
			return
		}
		k := statusDeviceKey{User: j.User, Server: j.Server, Device: j.Device}
		if _, exists := seen[k]; exists {
			return
		}
		seen[k] = struct{}{}
		allDevices = append(allDevices, waTypes.JID{
			User:   j.User,
			Device: j.Device,
			Server: waTypes.HiddenUserServer,
		})
	}

	for _, d := range contactRawDevices {
		if d.Server == waTypes.HiddenUserServer && !isHostedStatusDevice(d) {
			add(d)
		}
	}

	if !ownLID.IsEmpty() && ownLID.Server == waTypes.HiddenUserServer {
		// Unconditionally include primary phone (Device 0) so the status always
		// appears under "My Status" on the owner's main phone.
		add(waTypes.JID{
			User:   ownLID.User,
			Device: 0,
			Server: waTypes.HiddenUserServer,
		})
		// Project every discovered own device (from PN or LID usync) onto ownLID.
		for _, d := range ownRawDevices {
			if isHostedStatusDevice(d) {
				continue
			}
			add(waTypes.JID{
				User:   ownLID.User,
				Device: d.Device,
				Server: waTypes.HiddenUserServer,
			})
		}
		// Include the sending device itself so phash covers the full device set
		// (EncryptMessageForDevices skips ownLID automatically when encrypting SKDMs).
		add(waTypes.JID{
			User:   ownLID.User,
			Device: ownLID.Device,
			Server: waTypes.HiddenUserServer,
		})

		for _, d := range allDevices {
			if d.User == ownLID.User && d.Device != ownLID.Device {
				ownTargetDeviceIDs = append(ownTargetDeviceIDs, d.Device)
			}
		}
		slices.Sort(ownTargetDeviceIDs)
	}
	return allDevices, ownTargetDeviceIDs
}

func statusPrivacySettingAttr(privType waTypes.StatusPrivacyType) string {
	switch privType {
	case waTypes.StatusPrivacyTypeWhitelist:
		return "allowlist"
	case waTypes.StatusPrivacyTypeBlacklist:
		return "denylist"
	default:
		return "contacts"
	}
}

func statusParticipantListHashV2(participants []waTypes.JID) string {
	strs := make([]string, len(participants))
	for i, p := range participants {
		strs[i] = p.ADString()
	}
	sort.Strings(strs)
	hash := sha256.Sum256([]byte(strings.Join(strs, "")))
	return fmt.Sprintf("2:%s", base64.RawStdEncoding.EncodeToString(hash[:6]))
}

func padStatusPlaintext(plaintext []byte) []byte {
	var b [1]byte
	_, _ = rand.Read(b[:])
	pad := b[0] & 0xf
	if pad == 0 {
		pad = 0xf
	}
	return append(plaintext, bytes.Repeat([]byte{pad}, int(pad))...)
}

func statusMediaType(msg *waE2E.Message) string {
	switch {
	case msg.ImageMessage != nil:
		return "image"
	case msg.VideoMessage != nil:
		if msg.VideoMessage.GetGifPlayback() {
			return "gif"
		}
		return "video"
	case msg.AudioMessage != nil:
		if msg.AudioMessage.GetPTT() {
			return "ptt"
		}
		return "audio"
	case msg.ExtendedTextMessage != nil && msg.ExtendedTextMessage.Title != nil:
		return "url"
	default:
		return ""
	}
}

// SendStatusBroadcast posts (or revokes) a WhatsApp Status (Story) to
// status@broadcast routed strictly via @lid (fixing tulir/whatsmeow#1293 / PR #1294
// across My Contacts, My Contacts Except..., and Only Share With...) and marks
// statuses as reshareable (CanBeReshared=true).
func SendStatusBroadcast(ctx context.Context, client *whatsmeow.Client, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
	if client == nil || client.Store == nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("client not initialized")
	}
	ApplyStatusReshareable(msg)

	internals := client.DangerousInternals()
	ownLID := internals.GetOwnLID()
	if ownLID.IsEmpty() || ownLID.Server != waTypes.HiddenUserServer {
		// Fallback for legacy non-LID accounts.
		return client.SendMessage(ctx, waTypes.StatusBroadcastJID, msg)
	}

	// 1. Resolve status privacy + LID-only recipients (supports Contacts, Blacklist, and Whitelist).
	privOpts, err := client.GetStatusPrivacy(ctx)
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("failed to get status privacy: %w", err)
	}
	priv := whatsmeow.DefaultStatusPrivacy[0]
	if len(privOpts) > 0 {
		priv = privOpts[0]
	}

	var allContacts map[waTypes.JID]waTypes.ContactInfo
	if priv.Type != waTypes.StatusPrivacyTypeWhitelist && client.Store.Contacts != nil {
		allContacts, err = client.Store.Contacts.GetAllContacts(ctx)
		if err != nil {
			return whatsmeow.SendResponse{}, fmt.Errorf("failed to read contacts: %w", err)
		}
	}

	recipients, err := ResolveLIDStatusRecipients(ctx, ownLID, priv, allContacts, client.Store.LIDs)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	if len(recipients) == 0 {
		return whatsmeow.SendResponse{}, fmt.Errorf("no eligible LID recipients found for status privacy=%s", priv.Type)
	}

	// 2. Ensure MessageSecret when reporting token is required.
	if internals.ShouldIncludeReportingToken(msg) {
		if msg.MessageContextInfo == nil {
			msg.MessageContextInfo = &waE2E.MessageContextInfo{}
		}
		if len(msg.MessageContextInfo.MessageSecret) == 0 {
			sec := make([]byte, 32)
			_, _ = rand.Read(sec)
			msg.MessageContextInfo.MessageSecret = sec
		}
	}

	// 3. Marshal & encrypt payload using Signal SenderKey bound to ownLID.
	to := waTypes.StatusBroadcastJID
	msgID := client.GenerateMessageID()
	plaintext, err := proto.Marshal(msg)
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("marshal status message: %w", err)
	}

	builder := groups.NewGroupSessionBuilder(client.Store, store.SignalProtobufSerializer)
	senderKeyName := protocol.NewSenderKeyName(to.String(), ownLID.SignalAddress())
	signalSKD, err := builder.Create(ctx, senderKeyName)
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("create sender key for status: %w", err)
	}
	skdPlaintext, err := proto.Marshal(&waE2E.Message{
		SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{
			GroupID:                             proto.String(to.String()),
			AxolotlSenderKeyDistributionMessage: signalSKD.Serialize(),
		},
	})
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("marshal SKDM for status: %w", err)
	}

	cipher := groups.NewGroupCipher(builder, senderKeyName, client.Store)
	encrypted, err := cipher.Encrypt(ctx, padStatusPlaintext(plaintext))
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("encrypt status payload: %w", err)
	}
	ciphertext := encrypted.SignedSerialize()

	// 4. Resolve recipient devices:
	//    - Third-party contacts are queried via @lid (PN usync returns empty for LID contacts).
	//    - Own devices are queried via own PN (@s.whatsapp.net) + own LID and projected onto
	//      ownLID with primary device 0 guaranteed, so the status always appears under "My Status".
	contactRecipients := make([]waTypes.JID, 0, len(recipients))
	for _, r := range recipients {
		if r.User != ownLID.User {
			contactRecipients = append(contactRecipients, r)
		}
	}

	var contactRawDevices []waTypes.JID
	if len(contactRecipients) > 0 {
		contactRawDevices, err = client.GetUserDevices(ctx, contactRecipients)
		if err != nil {
			return whatsmeow.SendResponse{}, fmt.Errorf("failed to get status recipient devices: %w", err)
		}
	}

	var ownRawDevices []waTypes.JID
	ownPN := internals.GetOwnID().ToNonAD()
	if !ownPN.IsEmpty() {
		if devs, ownErr := client.GetUserDevices(ctx, []waTypes.JID{ownPN}); ownErr == nil {
			ownRawDevices = append(ownRawDevices, devs...)
		}
	}
	if devs, ownErr := client.GetUserDevices(ctx, []waTypes.JID{ownLID.ToNonAD()}); ownErr == nil {
		ownRawDevices = append(ownRawDevices, devs...)
	}

	allDevices, ownDeviceIDs := mergeStatusDevices(contactRawDevices, ownRawDevices, ownLID)

	encAttrs := waBinary.Attrs{}
	msgType := "text"
	mediaType := statusMediaType(msg)
	if mediaType != "" {
		msgType = "media"
	}
	attrs := waBinary.Attrs{
		"id":   msgID,
		"type": msgType,
		"to":   to,
	}
	isRevoke := msg.ProtocolMessage != nil && msg.ProtocolMessage.GetType() == waE2E.ProtocolMessage_REVOKE
	if isRevoke {
		attrs["edit"] = string(waTypes.EditAttributeSenderRevoke)
		encAttrs["decrypt-fail"] = string(events.DecryptFailHide)
	}

	participantNodes, includeIdentity, err := internals.EncryptMessageForDevices(ctx, allDevices, msgID, skdPlaintext, nil, encAttrs)
	if err != nil {
		return whatsmeow.SendResponse{}, fmt.Errorf("encrypt SKDM for status devices: %w", err)
	}

	ownPrimary := waTypes.JID{User: ownLID.User, Device: 0, Server: waTypes.HiddenUserServer}
	ownPrimaryEncrypted := false
	for _, pn := range participantNodes {
		if j, ok := pn.Attrs["jid"].(waTypes.JID); ok && j.User == ownLID.User && j.Device == 0 {
			ownPrimaryEncrypted = true
			break
		}
	}
	if !ownPrimaryEncrypted && ownLID.Device != 0 {
		fmt.Printf("⚠️ [STATUS] primary phone %s was not encrypted in SKDM fanout — adding bare participant fallback\n", ownPrimary)
		participantNodes = append(participantNodes, waBinary.Node{
			Tag:   "to",
			Attrs: waBinary.Attrs{"jid": ownPrimary},
		})
	}

	phash := statusParticipantListHashV2(allDevices)
	attrs["phash"] = phash

	content := []waBinary.Node{{
		Tag:     "participants",
		Content: participantNodes,
	}}
	if includeIdentity {
		content = append(content, internals.MakeDeviceIdentityNode())
	}
	skMsg := waBinary.Node{
		Tag:     "enc",
		Content: ciphertext,
		Attrs:   waBinary.Attrs{"v": "2", "type": "skmsg"},
	}
	if mediaType != "" {
		skMsg.Attrs["mediatype"] = mediaType
	}
	content = append(content, skMsg)
	if internals.ShouldIncludeReportingToken(msg) && len(msg.GetMessageContextInfo().GetMessageSecret()) > 0 {
		content = append(content, internals.GetMessageReportingToken(plaintext, msg, ownLID, to, msgID))
	}
	// Attach <meta status_setting="..."/> on actual status posts (omitted on revokes/reactions per WA Web).
	if !isRevoke && msg.ReactionMessage == nil {
		content = append(content, waBinary.Node{
			Tag:   "meta",
			Attrs: waBinary.Attrs{"status_setting": statusPrivacySettingAttr(priv.Type)},
		})
	}

	node := waBinary.Node{
		Tag:     "message",
		Attrs:   attrs,
		Content: content,
	}

	_ = internals.AddRecentMessage(ctx, to, msgID, msg, nil)
	if client.Store.MsgSecrets != nil && len(msg.GetMessageContextInfo().GetMessageSecret()) > 0 {
		_ = client.Store.MsgSecrets.PutMessageSecret(ctx, to, ownLID, msgID, msg.GetMessageContextInfo().GetMessageSecret())
	}
	respChan := internals.WaitResponse(msgID)
	if _, err := internals.SendNodeAndGetData(ctx, node); err != nil {
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, fmt.Errorf("send status node: %w", err)
	}

	var respNode *waBinary.Node
	select {
	case respNode = <-respChan:
	case <-time.After(60 * time.Second):
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, whatsmeow.ErrMessageTimedOut
	case <-ctx.Done():
		internals.CancelResponse(msgID, respChan)
		return whatsmeow.SendResponse{}, ctx.Err()
	}

	ag := respNode.AttrGetter()
	resp := whatsmeow.SendResponse{
		ID:        msgID,
		Timestamp: ag.UnixTime("t"),
		ServerID:  waTypes.MessageServerID(ag.OptionalInt("server_id")),
	}
	if errCode := ag.Int("error"); errCode != 0 {
		fmt.Printf("⚠️ [STATUS] server error %d (privacy=%s lidRecipients=%d devices=%d ownDevices=%v ownPrimary=%v type=%s media=%s)\n",
			errCode, priv.Type, len(recipients), len(allDevices), ownDeviceIDs, ownPrimaryEncrypted, msgType, mediaType)
		return resp, fmt.Errorf("%w %d", whatsmeow.ErrServerReturnedError, errCode)
	}
	if expectedPHash := ag.OptionalString("phash"); expectedPHash != "" && expectedPHash != phash {
		fmt.Printf("⚠️ [STATUS] server returned different phash (%s != %s) for %s\n", phash, expectedPHash, msgID)
	}
	fmt.Printf("✅ [STATUS] posted %s via LID (privacy=%s setting=%s recipients=%d devices=%d ownDevices=%v ownPrimary=%v reshareable=true)\n",
		msgID, priv.Type, statusPrivacySettingAttr(priv.Type), len(recipients), len(allDevices), ownDeviceIDs, ownPrimaryEncrypted)
	return resp, nil
}

const (
	DefaultStatusSplitSeconds = 60
	MinStatusSplitSeconds     = 10
	MaxStatusSplitSeconds     = 90
	MaxStatusSplitParts       = 20
)

// ClampStatusSplitSeconds normalizes a requested video status chunk duration
// (defaulting to 60s, clamped between 10s and 90s).
func ClampStatusSplitSeconds(sec int) int {
	if sec <= 0 {
		return DefaultStatusSplitSeconds
	}
	if sec < MinStatusSplitSeconds {
		return MinStatusSplitSeconds
	}
	if sec > MaxStatusSplitSeconds {
		return MaxStatusSplitSeconds
	}
	return sec
}

// ProbeVideoCodec returns the lowercase codec name of the first video stream
// (e.g. "h264", "hevc", "vp9") using ffprobe, or "" if unavailable.
func ProbeVideoCodec(videoPath string) string {
	ffprobePath, cleanup, err := GetFFprobePath()
	if err != nil {
		return ""
	}
	defer cleanup()
	out, err := exec.Command(ffprobePath,
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=codec_name",
		"-of", "default=noprint_wrappers=1:nokey=1",
		videoPath,
	).Output()
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(out)))
}

// ProbeAudioCodec returns the lowercase codec name of the first audio stream
// (e.g. "aac", "opus", "mp3") using ffprobe, or "" if unavailable.
func ProbeAudioCodec(videoPath string) string {
	ffprobePath, cleanup, err := GetFFprobePath()
	if err != nil {
		return ""
	}
	defer cleanup()
	out, err := exec.Command(ffprobePath,
		"-v", "error",
		"-select_streams", "a:0",
		"-show_entries", "stream=codec_name",
		"-of", "default=noprint_wrappers=1:nokey=1",
		videoPath,
	).Output()
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(out)))
}

func activeVideoProfile() (preset string, maxHeight int, threads int, targetMaxMB int) {
	preset = "ultrafast"
	maxHeight = 480
	threads = 1
	targetMaxMB = 15
	if conf, err := config.LoadConfig(); err == nil && conf != nil {
		if p := strings.TrimSpace(conf.Video.Preset); p != "" {
			preset = p
		}
		if conf.Video.MaxHeight >= 240 && conf.Video.MaxHeight <= 1080 {
			maxHeight = conf.Video.MaxHeight
		}
		if conf.Video.Threads >= 1 && conf.Video.Threads <= 16 {
			threads = conf.Video.Threads
		}
		if conf.Video.TargetMaxMB >= 5 && conf.Video.TargetMaxMB <= 60 {
			targetMaxMB = conf.Video.TargetMaxMB
		}
	}
	return preset, maxHeight, threads, targetMaxMB
}

// TargetVideoBitrateKbps computes a safe video bitrate (kbps) to keep an MP4 of
// durationSec within targetMaxMB (accounting for container overhead & audio).
func TargetVideoBitrateKbps(targetMaxMB int, durationSec uint32, audioKbps int) int {
	if targetMaxMB <= 0 || durationSec == 0 {
		return 0
	}
	// Reserve 12% headroom for MP4 muxing overhead + rate-control spikes.
	usableKbits := float64(targetMaxMB) * 1024.0 * 8.0 * 0.88
	totalKbps := int(usableKbits / float64(durationSec))
	vidKbps := totalKbps - audioKbps
	if vidKbps < 150 {
		vidKbps = 150
	}
	if vidKbps > 1400 {
		vidKbps = 1400
	}
	return vidKbps
}

// EnsureWhatsAppStatusMP4 converts non-MP4 or non-H.264 video files (e.g. .mov,
// .mkv, .webm, HEVC .mp4) into a WhatsApp-compatible H.264/AAC MP4 at dstPath.
// Returns true if converted.
func EnsureWhatsAppStatusMP4(srcPath, dstPath, mimeType string) bool {
	lower := strings.ToLower(strings.TrimSpace(mimeType))
	if lower == "video/mp4" {
		codec := ProbeVideoCodec(srcPath)
		if codec == "" || codec == "h264" {
			return false
		}
	}
	ffmpegPath, cleanup, err := GetFFmpegPath()
	if err != nil {
		return false
	}
	defer cleanup()

	preset, _, threads, _ := activeVideoProfile()
	audioArgs := []string{"-c:a", "aac", "-b:a", "96k"}
	if ProbeAudioCodec(srcPath) == "aac" {
		audioArgs = []string{"-c:a", "copy"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	args := []string{
		"-y", "-threads", strconv.Itoa(threads), "-i", srcPath,
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
		"-c:v", "libx264", "-preset", preset, "-tune", "fastdecode", "-pix_fmt", "yuv420p",
	}
	args = append(args, audioArgs...)
	args = append(args, "-movflags", "+faststart", dstPath)
	return exec.CommandContext(ctx, ffmpegPath, args...).Run() == nil
}

// IsVideoDocument returns true when a WhatsApp DocumentMessage carries a video
// MIME type or a common video file extension (handles application/octet-stream).
func IsVideoDocument(mimeType, fileName string) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mimeType)), "video/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(fileName))) {
	case ".mp4", ".mov", ".mkv", ".webm", ".avi", ".m4v", ".3gp", ".ts", ".flv", ".mpeg", ".mpg", ".wmv":
		return true
	}
	return false
}

// IsHTTP413Error reports whether an upload error indicates WhatsApp's CDN
// rejected the media payload as too large (HTTP 413).
func IsHTTP413Error(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "413") || strings.Contains(s, "payload too large")
}

// CompressVideoFast re-encodes a video quickly on low-vCPU hosts (default:
// ultrafast, 1 thread, 480p, 24fps) with a duration-based bitrate cap so it
// fits within targetMaxMB for WhatsApp's /mms/video CDN.
func CompressVideoFast(srcPath, dstPath string, targetMaxMB int, durationSec uint32, hd bool) bool {
	ffmpegPath, cleanup, err := GetFFmpegPath()
	if err != nil {
		return false
	}
	defer cleanup()

	preset, maxH, threads, cfgTargetMB := activeVideoProfile()
	if targetMaxMB <= 0 {
		targetMaxMB = cfgTargetMB
	}
	if hd && maxH < 720 {
		maxH = 720
	}

	audioKbps := 64
	if targetMaxMB >= 25 {
		audioKbps = 96
	}
	scaleFilter := fmt.Sprintf("scale=-2:'min(%d,ih)',scale=trunc(iw/2)*2:trunc(ih/2)*2", maxH)

	args := []string{
		"-y", "-threads", strconv.Itoa(threads), "-i", srcPath,
		"-vf", scaleFilter,
		"-r", "24",
		"-c:v", "libx264", "-preset", preset, "-tune", "fastdecode", "-pix_fmt", "yuv420p",
	}
	if vidKbps := TargetVideoBitrateKbps(targetMaxMB, durationSec, audioKbps); vidKbps > 0 {
		args = append(args,
			"-b:v", fmt.Sprintf("%dk", vidKbps),
			"-maxrate", fmt.Sprintf("%dk", vidKbps+100),
			"-bufsize", fmt.Sprintf("%dk", vidKbps*2),
		)
	} else {
		args = append(args, "-crf", "30")
	}

	if ProbeAudioCodec(srcPath) == "aac" && targetMaxMB >= 25 {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", audioKbps), "-ac", "2")
	}
	args = append(args, "-movflags", "+faststart", dstPath)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	return exec.CommandContext(ctx, ffmpegPath, args...).Run() == nil
}

// CompressVideoForWhatsApp compresses a video using the fast low-CPU profile.
func CompressVideoForWhatsApp(srcPath, dstPath string) bool {
	_, secs := ExtractVideoMeta(srcPath)
	return CompressVideoFast(srcPath, dstPath, 0, secs, false)
}

func collectSplitParts(outDir string) ([]string, error) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, fmt.Errorf("read split output: %w", err)
	}
	var parts []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".mp4") {
			continue
		}
		info, statErr := e.Info()
		if statErr != nil || info.Size() == 0 {
			continue
		}
		parts = append(parts, filepath.Join(outDir, e.Name()))
	}
	sort.Strings(parts)
	return parts, nil
}

func clearSplitParts(outDir string) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".mp4") {
			_ = os.Remove(filepath.Join(outDir, e.Name()))
		}
	}
}

// SplitVideoForStatus splits a video file into WhatsApp-compatible H.264/AAC
// +faststart MP4 chunks of segmentSeconds each inside outDir.
func SplitVideoForStatus(srcPath, outDir string, segmentSeconds int) ([]string, error) {
	parts, _, err := SplitVideoForStatusWithMode(srcPath, outDir, segmentSeconds)
	return parts, err
}

// SplitVideoForStatusWithMode splits a video into status MP4 chunks inside
// outDir and reports whether the instant H.264 stream-copy path was used
// (near-zero CPU, typically 1-3s) instead of full libx264 re-encoding.
func SplitVideoForStatusWithMode(srcPath, outDir string, segmentSeconds int) ([]string, bool, error) {
	seg := ClampStatusSplitSeconds(segmentSeconds)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, false, fmt.Errorf("create split directory: %w", err)
	}
	ffmpegPath, cleanup, err := GetFFmpegPath()
	if err != nil {
		return nil, false, fmt.Errorf("ffmpeg unavailable: %w", err)
	}
	defer cleanup()

	pattern := filepath.Join(outDir, "part_%03d.mp4")
	videoCodec := ProbeVideoCodec(srcPath)
	audioCodec := ProbeAudioCodec(srcPath)

	// Fast path: when the source video is already H.264, split with stream-copy
	// (no video re-encode). On a 0.4 vCPU container this finishes in ~1-3s
	// instead of 15-30+ minutes.
	if videoCodec == "h264" {
		copyArgs := []string{
			"-y", "-i", srcPath,
			"-map", "0:v:0", "-map", "0:a?",
			"-c:v", "copy",
		}
		if audioCodec == "" || audioCodec == "aac" {
			copyArgs = append(copyArgs, "-c:a", "copy")
		} else {
			copyArgs = append(copyArgs, "-c:a", "aac", "-b:a", "96k")
		}
		copyArgs = append(copyArgs,
			"-f", "segment",
			"-segment_time", strconv.Itoa(seg),
			"-reset_timestamps", "1",
			"-avoid_negative_ts", "make_zero",
			"-segment_format_options", "movflags=+faststart",
			pattern,
		)

		copyCtx, copyCancel := context.WithTimeout(context.Background(), 3*time.Minute)
		copyErr := exec.CommandContext(copyCtx, ffmpegPath, copyArgs...).Run()
		copyCancel()

		if copyErr == nil {
			parts, readErr := collectSplitParts(outDir)
			if readErr == nil && len(parts) > 0 {
				if len(parts) > MaxStatusSplitParts {
					return nil, true, fmt.Errorf("video splits into %d parts (max %d); use a larger chunk duration (e.g. --split=90)", len(parts), MaxStatusSplitParts)
				}
				return parts, true, nil
			}
		}
		clearSplitParts(outDir)
	}

	// Fallback: transcode non-H.264 sources (HEVC/VP9/AV1) using the low-CPU profile.
	preset, maxH, threads, _ := activeVideoProfile()
	scaleFilter := fmt.Sprintf("scale=-2:'min(%d,ih)',scale=trunc(iw/2)*2:trunc(ih/2)*2", maxH)
	audioArgs := []string{"-c:a", "aac", "-b:a", "96k"}
	if audioCodec == "aac" {
		audioArgs = []string{"-c:a", "copy"}
	}
	args := []string{
		"-y", "-threads", strconv.Itoa(threads), "-i", srcPath,
		"-vf", scaleFilter,
		"-r", "24",
		"-c:v", "libx264", "-preset", preset, "-tune", "fastdecode", "-pix_fmt", "yuv420p",
		"-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", seg),
		"-sc_threshold", "0",
	}
	args = append(args, audioArgs...)
	args = append(args,
		"-f", "segment",
		"-segment_time", strconv.Itoa(seg),
		"-reset_timestamps", "1",
		"-segment_format_options", "movflags=+faststart",
		pattern,
	)

	encCtx, encCancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer encCancel()
	cmd := exec.CommandContext(encCtx, ffmpegPath, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 200 {
			msg = msg[len(msg)-200:]
		}
		return nil, false, fmt.Errorf("ffmpeg split failed: %w (%s)", err, msg)
	}

	parts, err := collectSplitParts(outDir)
	if err != nil {
		return nil, false, err
	}
	if len(parts) == 0 {
		return nil, false, fmt.Errorf("ffmpeg produced no output chunks")
	}
	if len(parts) > MaxStatusSplitParts {
		return nil, false, fmt.Errorf("video splits into %d parts (max %d); use a larger chunk duration (e.g. --split=90)", len(parts), MaxStatusSplitParts)
	}
	return parts, false, nil
}
