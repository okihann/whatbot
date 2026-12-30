package botcmd

import (
	"testing"

	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestParseTesperArgsSupportsGroupIDFromDMAndGroup(t *testing.T) {
	dmChat := waTypes.NewJID("6289518982654", waTypes.DefaultUserServer)
	grpChat := waTypes.NewJID("120363000000000001", waTypes.GroupServer)

	// 1. From DM with explicit JID + pipe + custom text
	gid, tmpl, ok := parseTesperArgs("120363999999999999@g.us | Hey @user!", dmChat, false)
	if !ok || gid.String() != "120363999999999999@g.us" || tmpl != "Hey @user!" {
		t.Fatalf("DM pipe case failed: (%s, %q, %v)", gid, tmpl, ok)
	}

	// 2. From DM with bare group ID + space + text
	gid, tmpl, ok = parseTesperArgs("120363999999999999 Halo @user", dmChat, false)
	if !ok || gid.String() != "120363999999999999@g.us" || tmpl != "Halo @user" {
		t.Fatalf("DM bare ID case failed: (%s, %q, %v)", gid, tmpl, ok)
	}

	// 3. From DM with no group ID -> must fail cleanly
	if _, _, ok := parseTesperArgs("Halo @user", dmChat, false); ok {
		t.Fatal("expected DM without group ID to fail")
	}

	// 4. Inside a group with plain text -> targets current group
	gid, tmpl, ok = parseTesperArgs("Hello @user", grpChat, true)
	if !ok || gid.String() != grpChat.String() || tmpl != "Hello @user" {
		t.Fatalf("Group default case failed: (%s, %q, %v)", gid, tmpl, ok)
	}

	// 5. Inside a group targeting ANOTHER group ID
	gid, tmpl, ok = parseTesperArgs("120363888888888888@g.us | Yo @user", grpChat, true)
	if !ok || gid.String() != "120363888888888888@g.us" || tmpl != "Yo @user" {
		t.Fatalf("Cross-group tesper failed: (%s, %q, %v)", gid, tmpl, ok)
	}
}

func TestParseGroupWhisperArgsSupportsGroupIDFromDMAndGroup(t *testing.T) {
	dmMsg := &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:    waTypes.NewJID("6289518982654", waTypes.DefaultUserServer),
				IsGroup: false,
			},
		},
	}
	grpJID := waTypes.NewJID("120363000000000001", waTypes.GroupServer)
	grpMsg := &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:    grpJID,
				IsGroup: true,
			},
		},
	}

	// 1. From DM with 3-part "<groupID> | <phone> | <message>"
	gid, target, secret, ok := parseGroupWhisperArgs("120363999999999999 | 628999778909 | secret | msg", dmMsg)
	if !ok || gid.String() != "120363999999999999@g.us" || target != "628999778909" || secret != "secret | msg" {
		t.Fatalf("DM 3-part pm failed: (%s, %q, %q, %v)", gid, target, secret, ok)
	}

	// 2. From DM with only 2 parts -> rejected (missing group ID)
	if _, _, _, ok := parseGroupWhisperArgs("628999778909 | secret", dmMsg); ok {
		t.Fatal("expected DM 2-part pm without group ID to fail")
	}

	// 3. Inside group with 2-part "<phone> | <message>" -> uses current group
	gid, target, secret, ok = parseGroupWhisperArgs("628999778909 | hi there", grpMsg)
	if !ok || gid.String() != grpJID.String() || target != "628999778909" || secret != "hi there" {
		t.Fatalf("Group 2-part pm failed: (%s, %q, %q, %v)", gid, target, secret, ok)
	}
}
