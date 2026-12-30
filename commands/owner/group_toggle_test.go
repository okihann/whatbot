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

func TestDisableAndEnableGroupSyncsBotStore(t *testing.T) {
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

	botJID := waTypes.NewJID("6289518982654", waTypes.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{ID: &botJID}}

	const groupID = "120363000000000000@g.us"
	cats := allCommandCategories()
	if err := setTenantGroupsDisabled(client, true); err != nil {
		t.Fatalf("setTenantGroupsDisabled(true): %v", err)
	}
	if err := disableGroupInStores(groupID, cats); err != nil {
		t.Fatalf("disableGroupInStores: %v", err)
	}

	gcfg, err := botStore.GetGroupConfig(groupID)
	if err != nil {
		t.Fatalf("GetGroupConfig after disable: %v", err)
	}
	if !gcfg.Banned || gcfg.ExplicitlyEnabled || gcfg.WelcomeEnabled || gcfg.GoodbyeEnabled || !gcfg.DisabledCategories["general"] {
		t.Fatalf("expected group banned & categories/welcome/goodbye disabled in BotStore, got %+v", gcfg)
	}
	if !handlers.IsGroupDisabled(client, groupID) {
		t.Fatal("expected group to report disabled")
	}
	if !handlers.IsGroupDisabled(client, "120363111111111111@g.us") {
		t.Fatal("expected unlisted group to report disabled under tenant All-Groups Lock")
	}

	// Re-enabling a single group unlocks only that group.
	if err := enableGroupInStores(groupID); err != nil {
		t.Fatalf("enableGroupInStores: %v", err)
	}
	gcfg, err = botStore.GetGroupConfig(groupID)
	if err != nil {
		t.Fatalf("GetGroupConfig after enable: %v", err)
	}
	if gcfg.Banned || !gcfg.ExplicitlyEnabled || !gcfg.WelcomeEnabled || len(gcfg.DisabledCategories) != 0 {
		t.Fatalf("expected group re-enabled in BotStore, got %+v", gcfg)
	}
	if handlers.IsGroupDisabled(client, groupID) {
		t.Fatal("expected explicitly enabled group to be active")
	}
	if !handlers.IsGroupDisabled(client, "120363111111111111@g.us") {
		t.Fatal("expected other group to stay disabled until .enablegroup all")
	}

	// Clearing tenant lock re-enables all other groups too.
	if err := setTenantGroupsDisabled(client, false); err != nil {
		t.Fatalf("setTenantGroupsDisabled(false): %v", err)
	}
	if handlers.IsGroupDisabled(client, "120363111111111111@g.us") {
		t.Fatal("expected other group to be enabled after clearing tenant All-Groups Lock")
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
