package utils

import (
	"context"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestBuildStickerReactionMessage(t *testing.T) {
	parent := &waCommon.MessageKey{
		RemoteJID:   proto.String("120363000001@g.us"),
		FromMe:      proto.Bool(false),
		ID:          proto.String("3EB0TESTMSGID"),
		Participant: proto.String("628123456789@s.whatsapp.net"),
	}
	uploaded := whatsmeow.UploadResponse{
		URL:           "https://mmg.whatsapp.net/test.webp",
		DirectPath:    "/v/t62.15575-24/test",
		MediaKey:      []byte("12345678901234567890123456789012"),
		FileSHA256:    []byte("sha"),
		FileEncSHA256: []byte("encsha"),
		FileLength:    2048,
	}

	msg, err := BuildStickerReactionMessage(parent, uploaded, false)
	if err != nil {
		t.Fatalf("BuildStickerReactionMessage error: %v", err)
	}
	assoc := msg.GetMessageContextInfo().GetMessageAssociation()
	if assoc == nil {
		t.Fatalf("expected MessageAssociation to be populated")
	}
	if assoc.GetAssociationType() != waE2E.MessageAssociation_STICKER_ANNOTATION {
		t.Fatalf("expected STICKER_ANNOTATION, got %v", assoc.GetAssociationType())
	}
	if assoc.GetParentMessageKey().GetID() != "3EB0TESTMSGID" {
		t.Fatalf("unexpected parent ID: %q", assoc.GetParentMessageKey().GetID())
	}
	if msg.GetStickerMessage().GetMimetype() != "image/webp" {
		t.Fatalf("unexpected sticker mime: %q", msg.GetStickerMessage().GetMimetype())
	}
	if len(msg.GetMessageContextInfo().GetMessageSecret()) != 32 {
		t.Fatalf("expected 32-byte MessageSecret")
	}
}

func TestBuildPerViewerMentionMessage(t *testing.T) {
	alice := waTypes.NewJID("6281110001", waTypes.DefaultUserServer)
	bob := waTypes.NewJID("9990002", waTypes.HiddenUserServer)

	m1 := BuildPerViewerMentionMessage("Halo @user 🌀", alice)
	if got := m1.GetExtendedTextMessage().GetText(); got != "Halo @6281110001 🌀" {
		t.Fatalf("unexpected alice text: %q", got)
	}
	if mentions := m1.GetExtendedTextMessage().GetContextInfo().GetMentionedJID(); len(mentions) != 1 || mentions[0] != "6281110001@s.whatsapp.net" {
		t.Fatalf("unexpected alice mentions: %v", mentions)
	}

	m2 := BuildPerViewerMentionMessage("Selamat datang", bob)
	if got := m2.GetExtendedTextMessage().GetText(); !strings.Contains(got, "@9990002") {
		t.Fatalf("expected fallback appended mention for bob, got %q", got)
	}
	if mentions := m2.GetExtendedTextMessage().GetContextInfo().GetMentionedJID(); len(mentions) != 1 || mentions[0] != "9990002@lid" {
		t.Fatalf("unexpected bob mentions: %v", mentions)
	}
}

func TestEncryptEphemeralGroupSKMsg(t *testing.T) {
	group := waTypes.NewJID("120363000001", waTypes.GroupServer)
	sender := waTypes.NewJID("9990001", waTypes.HiddenUserServer)

	ciphertext, err := encryptEphemeralGroupSKMsg(context.Background(), group, sender, "...")
	if err != nil {
		t.Fatalf("encryptEphemeralGroupSKMsg: %v", err)
	}
	if len(ciphertext) < 32 {
		t.Fatalf("expected valid signed SenderKey ciphertext, got %d bytes", len(ciphertext))
	}
}

func TestBuildGroupWhisperMessageAndTargetResolution(t *testing.T) {
	target := waTypes.NewJID("9990002", waTypes.HiddenUserServer)
	msg := BuildGroupWhisperMessage(target, "cuma lu yg bisa lihat chat ini")
	if got := msg.GetExtendedTextMessage().GetText(); got != "@9990002 cuma lu yg bisa lihat chat ini" {
		t.Fatalf("unexpected whisper text: %q", got)
	}
	if mentions := msg.GetExtendedTextMessage().GetContextInfo().GetMentionedJID(); len(mentions) != 1 || mentions[0] != "9990002@lid" {
		t.Fatalf("unexpected whisper mentions: %v", mentions)
	}

	gi := &waTypes.GroupInfo{
		AddressingMode: waTypes.AddressingModeLID,
		Participants: []waTypes.GroupParticipant{
			{
				JID:         waTypes.NewJID("9990002", waTypes.HiddenUserServer),
				LID:         waTypes.NewJID("9990002", waTypes.HiddenUserServer),
				PhoneNumber: waTypes.NewJID("628999778909", waTypes.DefaultUserServer),
			},
		},
	}
	resolved, ok := resolveGroupParticipantTarget(gi, "628999778909", true)
	if !ok || resolved.String() != "9990002@lid" {
		t.Fatalf("expected phone lookup to resolve to 9990002@lid, got (%s, %v)", resolved, ok)
	}
}

func TestNormalizeGroupJID(t *testing.T) {
	if gid, ok := NormalizeGroupJID("120363000000000001@g.us", false); !ok || gid.String() != "120363000000000001@g.us" {
		t.Fatalf("expected full group JID, got (%s, %v)", gid, ok)
	}
	if gid, ok := NormalizeGroupJID("120363000000000001", false); !ok || gid.String() != "120363000000000001@g.us" {
		t.Fatalf("expected modern bare group ID, got (%s, %v)", gid, ok)
	}
	if gid, ok := NormalizeGroupJID("628123456789-1600000000", false); !ok || gid.String() != "628123456789-1600000000@g.us" {
		t.Fatalf("expected legacy group ID, got (%s, %v)", gid, ok)
	}
	// Normal phone number must NOT be mistaken for a group ID when allowShortBareDigits=false.
	if _, ok := NormalizeGroupJID("628999778909", false); ok {
		t.Fatal("expected phone number to be rejected when allowShortBareDigits=false")
	}
	// Reject user JIDs.
	if _, ok := NormalizeGroupJID("628999778909@s.whatsapp.net", true); ok {
		t.Fatal("expected @s.whatsapp.net to be rejected as group JID")
	}
}
