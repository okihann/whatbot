package owner

import (
	db "bot/databases"
	"bot/handlers"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
)

func TestDisableAndEnableGroupIsolatedPerAccount(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	botStore, err := db.OpenBotStore(filepath.Join(tmp, "botdata.db"))
	if err != nil {
		t.Fatalf("OpenBotStore: %v", err)
	}
	prev := db.GetBotStore()
	db.SetBotStore(botStore)
	defer func() {
		db.SetBotStore(prev)
		_ = botStore.Close()
	}()

	botAJID := waTypes.NewJID("628111111111", waTypes.DefaultUserServer)
	botBJID := waTypes.NewJID("6289518982654", waTypes.DefaultUserServer)
	clientA := &whatsmeow.Client{Store: &store.Device{ID: &botAJID}}
	clientB := &whatsmeow.Client{Store: &store.Device{ID: &botBJID}}

	const sharedGroup = "120363000000000000@g.us"
	const otherGroup = "120363111111111111@g.us"
	cats := allCommandCategories()

	// Both linked accounts turn on All-Groups Lock and disable sharedGroup.
	if err := setTenantGroupsDisabled(clientA, true); err != nil {
		t.Fatalf("setTenantGroupsDisabled A: %v", err)
	}
	if err := disableGroupForAccount(clientAccountID(clientA), sharedGroup, cats); err != nil {
		t.Fatalf("disableGroupForAccount A: %v", err)
	}
	if err := setTenantGroupsDisabled(clientB, true); err != nil {
		t.Fatalf("setTenantGroupsDisabled B: %v", err)
	}
	if err := disableGroupForAccount(clientAccountID(clientB), sharedGroup, cats); err != nil {
		t.Fatalf("disableGroupForAccount B: %v", err)
	}

	if !handlers.IsGroupDisabled(clientA, sharedGroup) || !handlers.IsGroupDisabled(clientB, sharedGroup) {
		t.Fatal("expected sharedGroup disabled on both accounts")
	}
	if !handlers.IsGroupDisabled(clientA, otherGroup) || !handlers.IsGroupDisabled(clientB, otherGroup) {
		t.Fatal("expected unlisted group disabled under All-Groups Lock on both accounts")
	}

	// Account B enables sharedGroup ONLY -> MUST unlock Account B without unlocking Account A!
	if err := enableGroupForAccount(clientAccountID(clientB), sharedGroup); err != nil {
		t.Fatalf("enableGroupForAccount B: %v", err)
	}
	if handlers.IsGroupDisabled(clientB, sharedGroup) {
		t.Fatal("expected sharedGroup enabled on Account B")
	}
	if !handlers.IsGroupDisabled(clientA, sharedGroup) {
		t.Fatal("expected sharedGroup to STAY DISABLED on Account A when only Account B ran .enablegroup")
	}
	if !handlers.IsGroupDisabled(clientB, otherGroup) {
		t.Fatal("expected otherGroup to remain disabled on Account B until .enablegroup all")
	}

	// Clearing tenant lock on Account B unlocks Account B's otherGroup without touching Account A.
	if err := setTenantGroupsDisabled(clientB, false); err != nil {
		t.Fatalf("setTenantGroupsDisabled B false: %v", err)
	}
	if handlers.IsGroupDisabled(clientB, otherGroup) {
		t.Fatal("expected otherGroup enabled on Account B after clearing lock")
	}
	if !handlers.IsGroupDisabled(clientA, otherGroup) {
		t.Fatal("expected otherGroup to stay disabled on Account A")
	}
}

func TestClassifyJoinedGroupDistinguishesCommunityShells(t *testing.T) {
	regular := &waTypes.GroupInfo{
		JID:       waTypes.NewJID("111", waTypes.GroupServer),
		GroupName: waTypes.GroupName{Name: "Friends"},
	}
	if kind, label := classifyJoinedGroup(regular); kind != "regular" || label != "Friends" {
		t.Fatalf("regular = (%q, %q)", kind, label)
	}

	parent := &waTypes.GroupInfo{
		JID:         waTypes.NewJID("222", waTypes.GroupServer),
		GroupName:   waTypes.GroupName{Name: "School"},
		GroupParent: waTypes.GroupParent{IsParent: true},
	}
	if kind, label := classifyJoinedGroup(parent); kind != "community" || !strings.Contains(label, "Community") {
		t.Fatalf("parent = (%q, %q)", kind, label)
	}

	announce := &waTypes.GroupInfo{
		JID:               waTypes.NewJID("333", waTypes.GroupServer),
		GroupName:         waTypes.GroupName{Name: "School"},
		GroupIsDefaultSub: waTypes.GroupIsDefaultSub{IsDefaultSubGroup: true},
	}
	if kind, label := classifyJoinedGroup(announce); kind != "community" || !strings.Contains(label, "Announcements") {
		t.Fatalf("announce = (%q, %q)", kind, label)
	}
}
