package owner

import (
	db "bot/databases"
	"path/filepath"
	"testing"
)

func TestDisableAndEnableGroupSyncsBotStore(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	store, err := db.OpenBotStore(filepath.Join(tmp, "botdata.db"))
	if err != nil {
		t.Fatalf("OpenBotStore: %v", err)
	}
	prev := db.GetBotStore()
	db.SetBotStore(store)
	defer func() {
		db.SetBotStore(prev)
		_ = store.Close()
	}()

	const groupID = "120363000000000000@g.us"
	cats := allCommandCategories()
	if err := disableGroupInStores(groupID, cats); err != nil {
		t.Fatalf("disableGroupInStores: %v", err)
	}

	gcfg, err := store.GetGroupConfig(groupID)
	if err != nil {
		t.Fatalf("GetGroupConfig after disable: %v", err)
	}
	if !gcfg.Banned || gcfg.WelcomeEnabled || !gcfg.DisabledCategories["general"] {
		t.Fatalf("expected group banned & categories disabled in BotStore, got %+v", gcfg)
	}

	if err := enableGroupInStores(groupID); err != nil {
		t.Fatalf("enableGroupInStores: %v", err)
	}
	gcfg, err = store.GetGroupConfig(groupID)
	if err != nil {
		t.Fatalf("GetGroupConfig after enable: %v", err)
	}
	if gcfg.Banned || !gcfg.WelcomeEnabled || len(gcfg.DisabledCategories) != 0 {
		t.Fatalf("expected group re-enabled in BotStore, got %+v", gcfg)
	}
}
