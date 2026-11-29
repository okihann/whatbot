package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"testing"
	"time"

	db "bot/databases"
	"bot/handlers"
	"bot/types"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func newOfflineHTTPTransport() *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return nil, errors.New("offline test transport")
		},
	}
}

func TestNoCommandAliasCollisions(t *testing.T) {
	ownerOf := make(map[string]string, len(handlers.Commands))
	var names []string
	for name := range handlers.PrimaryCommands {
		names = append(names, name)
	}
	sort.Strings(names)

	var collisions []string
	for _, name := range names {
		cmd := handlers.PrimaryCommands[name]
		if prev, exists := ownerOf[name]; exists && prev != name {
			collisions = append(collisions, fmt.Sprintf("primary %q collided with %q", name, prev))
		}
		ownerOf[name] = name
		for _, a := range cmd.Aliases {
			al := strings.ToLower(strings.TrimSpace(a))
			if al == "" || al == name {
				continue
			}
			if _, isPrimary := handlers.PrimaryCommands[al]; isPrimary {
				collisions = append(collisions, fmt.Sprintf("alias %q of %q collides with primary command %q", al, name, al))
			}
			if prev, exists := ownerOf[al]; exists && prev != name {
				collisions = append(collisions, fmt.Sprintf("alias %q shared by %q and %q", al, prev, name))
			}
			ownerOf[al] = name
		}
	}

	if len(collisions) > 0 {
		for _, c := range collisions {
			t.Errorf("COLLISION: %s", c)
		}
	}
}

func TestExecuteAllCommandsSmoke(t *testing.T) {
	// Replace http.DefaultTransport with an offline *http.Transport so network-backed commands fail fast.
	prevTransport := http.DefaultTransport
	http.DefaultTransport = newOfflineHTTPTransport()
	defer func() { http.DefaultTransport = prevTransport }()

	dir := t.TempDir()
	botStore, err := db.OpenBotStore(filepath.Join(dir, "botdata.db"))
	if err != nil {
		t.Fatalf("OpenBotStore: %v", err)
	}
	defer botStore.Close()
	prevBotStore := db.GetBotStore()
	db.SetBotStore(botStore)
	defer db.SetBotStore(prevBotStore)

	noop := &store.NoopStore{}
	selfJID := waTypes.NewJID("628111222333", waTypes.DefaultUserServer)
	dev := &store.Device{
		ID:            &selfJID,
		PushName:      "TestBot",
		Identities:    noop,
		Sessions:      noop,
		PreKeys:       noop,
		SenderKeys:    noop,
		AppStateKeys:  noop,
		AppState:      noop,
		Contacts:      noop,
		ChatSettings:  noop,
		MsgSecrets:    noop,
		PrivacyTokens: noop,
		EventBuffer:   noop,
		LIDs:          noop,
		Container:     noop,
		Initialized:   true,
	}
	cli := whatsmeow.NewClient(dev, waLog.Noop)

	groupJID := waTypes.NewJID("120363000111222", waTypes.GroupServer)
	senderJID := waTypes.NewJID("628999888777", waTypes.DefaultUserServer)

	makeMsg := func(chat waTypes.JID, isGroup bool, text string, withQuote bool) *events.Message {
		var waMsg *waE2E.Message
		if withQuote {
			waMsg = &waE2E.Message{
				ExtendedTextMessage: &waE2E.ExtendedTextMessage{
					Text: proto.String(text),
					ContextInfo: &waE2E.ContextInfo{
						Participant: proto.String(senderJID.String()),
						StanzaID:    proto.String("QUOTED-1"),
						QuotedMessage: &waE2E.Message{
							Conversation: proto.String("quoted sample text"),
						},
					},
				},
			}
		} else {
			waMsg = &waE2E.Message{Conversation: proto.String(text)}
		}
		return &events.Message{
			Info: waTypes.MessageInfo{
				MessageSource: waTypes.MessageSource{
					Chat:     chat,
					Sender:   senderJID,
					IsGroup:  isGroup,
					IsFromMe: false,
				},
				ID:        "SMOKE-MSG-1",
				PushName:  "Tester",
				Timestamp: time.Now(),
			},
			Message: waMsg,
		}
	}

	// Commands that intentionally exit the process or execute shell/eval or sleep long.
	skipUnsafe := map[string]bool{
		"restart":  true,
		"shutdown": true,
		"eval":     true,
	}

	var names []string
	for name := range handlers.PrimaryCommands {
		names = append(names, name)
	}
	sort.Strings(names)

	var panics []string
	var slow []string
	tested := 0

	for _, name := range names {
		if skipUnsafe[name] {
			continue
		}
		cmd := handlers.PrimaryCommands[name]
		tested++

		scenarios := []struct {
			label string
			msg   *events.Message
			args  []string
		}{
			{"empty-group", makeMsg(groupJID, true, "."+name, false), nil},
			{"args-group", makeMsg(groupJID, true, "."+name+" test 123", true), []string{"test", "123"}},
			{"empty-dm", makeMsg(senderJID, false, "."+name, false), nil},
		}

		for _, sc := range scenarios {
			done := make(chan string, 1)
			go func(c types.Command, m *events.Message, a []string) {
				defer func() {
					if r := recover(); r != nil {
						done <- fmt.Sprintf("PANIC %s [%s]: %v\n%s", c.Name, sc.label, r, string(debug.Stack()))
						return
					}
					done <- ""
				}()
				c.Execute(cli, m, a)
			}(cmd, sc.msg, sc.args)

			select {
			case res := <-done:
				if res != "" {
					panics = append(panics, res)
				}
			case <-time.After(3 * time.Second):
				slow = append(slow, fmt.Sprintf("TIMEOUT >3s: %s [%s]", name, sc.label))
			}
		}
	}

	t.Logf("Smoke-tested %d primary commands across 3 scenarios each (%d invocations)", tested, tested*3)
	for _, s := range slow {
		t.Logf("SLOW: %s", s)
	}
	for _, p := range panics {
		t.Errorf("%s", p)
	}
	// Verify stubHTTPTransport didn't fail io/bytes imports
	_ = bytes.NewReader
	_ = io.EOF
}
