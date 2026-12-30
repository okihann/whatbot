package handlers

import (
	"path/filepath"
	"testing"

	"bot/ai"
	db "bot/databases"
	"bot/types"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestRequiresWebCommandAvailability(t *testing.T) {
	origPort := ai.AppConfig.ServerPort
	ai.AppConfig.ServerPort = "127.0.0.1:0"
	defer func() {
		_ = ai.StopWebServer()
		ai.AppConfig.ServerPort = origPort
	}()

	_ = ai.StopWebServer()

	normalCmd := types.Command{Name: "ping", RequiresWeb: false}
	webCmd := types.Command{Name: "snake", RequiresWeb: true}

	if !IsCommandAvailable(normalCmd) {
		t.Fatal("expected normal command to be available when web is OFF")
	}
	if IsCommandAvailable(webCmd) {
		t.Fatal("expected RequiresWeb command to be disabled when web is OFF")
	}

	if err := ai.StartWebServer(); err != nil {
		t.Fatalf("StartWebServer: %v", err)
	}
	if !IsCommandAvailable(webCmd) {
		t.Fatal("expected RequiresWeb command to be enabled when web is ON")
	}

	if err := ai.StopWebServer(); err != nil {
		t.Fatalf("StopWebServer: %v", err)
	}
	if IsCommandAvailable(webCmd) {
		t.Fatal("expected RequiresWeb command to be disabled again after StopWebServer")
	}
}

func TestDisabledGroupBlocksOwnerNormalCmdsMiddlewaresAndParticipants(t *testing.T) {
	tmp := t.TempDir()
	botStore, err := db.OpenBotStore(filepath.Join(tmp, "botdata.db"))
	if err != nil {
		t.Fatalf("OpenBotStore: %v", err)
	}
	prevStore := db.GetBotStore()
	db.SetBotStore(botStore)
	defer func() {
		db.SetBotStore(prevStore)
		_ = botStore.Close()
	}()

	botJID := waTypes.NewJID("628111111111", waTypes.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{ID: &botJID}}

	// Enable global tenant GroupsDisabled lock (as .disableallgroup does).
	if err := botStore.SaveTenant(&db.BotTenant{
		AccountID:      "628111111111",
		BotName:        "TestBot",
		GroupsDisabled: true,
	}); err != nil {
		t.Fatalf("SaveTenant: %v", err)
	}

	unlistedGroup := waTypes.NewJID("120363999999999999", waTypes.GroupServer)
	if !IsGroupDisabled(client, unlistedGroup.String()) {
		t.Fatal("expected unlisted group to be disabled when tenant GroupsDisabled=true")
	}

	// Backup and isolate handler hooks & commands.
	origMW := messageMiddlewares
	origSess := interactiveSessionHandlers
	origReact := reactionHandlers
	origPart := groupParticipantHandlers
	origPing, hadPing := Commands["ping"]
	origEnable, hadEnable := Commands["enablegroup"]
	defer func() {
		messageMiddlewares = origMW
		interactiveSessionHandlers = origSess
		reactionHandlers = origReact
		groupParticipantHandlers = origPart
		if hadPing {
			Commands["ping"] = origPing
		} else {
			delete(Commands, "ping")
		}
		if hadEnable {
			Commands["enablegroup"] = origEnable
		} else {
			delete(Commands, "enablegroup")
		}
	}()

	mwCalled := 0
	sessCalled := 0
	reactCalled := 0
	partCalled := 0
	pingCalled := 0
	enableCalled := 0

	messageMiddlewares = []MessageMiddlewareFunc{func(*whatsmeow.Client, *events.Message) bool {
		mwCalled++
		return false
	}}
	interactiveSessionHandlers = []InteractiveSessionFunc{func(*whatsmeow.Client, *events.Message) bool {
		sessCalled++
		return false
	}}
	reactionHandlers = []ReactionFunc{func(*whatsmeow.Client, *events.Message) bool {
		reactCalled++
		return false
	}}
	groupParticipantHandlers = []GroupParticipantFunc{func(*whatsmeow.Client, *events.GroupInfo) {
		partCalled++
	}}
	Commands["ping"] = types.Command{
		Name:     "ping",
		Category: "general",
		Execute:  func(*whatsmeow.Client, *events.Message, []string) { pingCalled++ },
	}
	Commands["enablegroup"] = types.Command{
		Name:      "enablegroup",
		Category:  "owner",
		OwnerOnly: true,
		Execute:   func(*whatsmeow.Client, *events.Message, []string) { enableCalled++ },
	}

	// Owner (IsFromMe=true) sends .ping in disabled group -> must stay completely silent!
	ownerPing := &events.Message{
		Info: waTypes.MessageInfo{
			MessageSource: waTypes.MessageSource{
				Chat:     unlistedGroup,
				Sender:   botJID,
				IsFromMe: true,
				IsGroup:  true,
			},
		},
		Message: &waE2E.Message{Conversation: proto.String(".ping")},
	}
	HandleCommand(client, ownerPing)
	if pingCalled != 0 || mwCalled != 0 || sessCalled != 0 {
		t.Fatalf("expected disabled group to block owner .ping/middlewares/sessions, got ping=%d mw=%d sess=%d", pingCalled, mwCalled, sessCalled)
	}

	// Reaction & participant join in disabled group -> must also stay silent!
	HandleCommand(client, &events.Message{
		Info:    ownerPing.Info,
		Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}},
	})
	HandleGroupParticipant(client, &events.GroupInfo{JID: unlistedGroup})
	if reactCalled != 0 || partCalled != 0 {
		t.Fatalf("expected disabled group to block reactions/participants, got react=%d part=%d", reactCalled, partCalled)
	}

	// Owner sends .enablegroup in disabled group -> MUST still execute so owner can unlock it!
	ownerEnable := &events.Message{
		Info:    ownerPing.Info,
		Message: &waE2E.Message{Conversation: proto.String(".enablegroup")},
	}
	HandleCommand(client, ownerEnable)
	if enableCalled != 1 {
		t.Fatalf("expected owner .enablegroup to run inside disabled group, got %d", enableCalled)
	}

	// Explicitly enabling this single group for THIS account unlocks ONLY this group on THIS account.
	if err := botStore.SaveTenantGroupState(&db.TenantGroupState{
		AccountID:         "628111111111",
		GroupJID:          unlistedGroup.String(),
		Banned:            false,
		ExplicitlyEnabled: true,
	}); err != nil {
		t.Fatalf("SaveTenantGroupState: %v", err)
	}
	if IsGroupDisabled(client, unlistedGroup.String()) {
		t.Fatal("expected explicitly enabled group to be active even while tenant GroupsDisabled=true")
	}
	otherGroup := waTypes.NewJID("120363888888888888", waTypes.GroupServer)
	if !IsGroupDisabled(client, otherGroup.String()) {
		t.Fatal("expected other group to remain disabled while tenant GroupsDisabled=true")
	}

	HandleCommand(client, ownerPing)
	if pingCalled != 1 {
		t.Fatalf("expected .ping to run after group re-enabled, got %d", pingCalled)
	}
}

func TestIsButtonReplyForOtherBot(t *testing.T) {
	botAJID := waTypes.NewJID("628111111111", waTypes.DefaultUserServer)
	botBJID := waTypes.NewJID("628222222222", waTypes.DefaultUserServer)
	clientA := &whatsmeow.Client{Store: &store.Device{ID: &botAJID}}
	clientB := &whatsmeow.Client{Store: &store.Device{ID: &botBJID}}

	// Button tap quoting Bot B's interactive message.
	btnTap := &events.Message{
		Message: &waE2E.Message{
			InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
				Body: &waE2E.InteractiveResponseMessage_Body{Text: proto.String("👥 Group: EN")},
				ContextInfo: &waE2E.ContextInfo{
					Participant: proto.String(botBJID.String()),
				},
			},
		},
	}

	if !IsButtonReplyForOtherBot(clientA, btnTap) {
		t.Fatal("expected Bot A to ignore button tap quoting Bot B's message")
	}
	if IsButtonReplyForOtherBot(clientB, btnTap) {
		t.Fatal("expected Bot B to handle button tap quoting its own message")
	}
}

