package botcmd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	db "bot/databases"
	"bot/handlers"

	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestCustomCommandPersistenceLoadAndBuiltinGuard(t *testing.T) {
	tmp := t.TempDir()
	botStore, err := db.OpenBotStore(filepath.Join(tmp, "botdata.db"))
	if err != nil {
		t.Fatalf("OpenBotStore: %v", err)
	}
	prev := db.GetBotStore()
	db.SetBotStore(botStore)
	defer func() {
		handlers.UnregisterCustomCommand("myrolltest")
		db.SetBotStore(prev)
		_ = botStore.Close()
	}()

	// Built-in command must never be overwritable.
	if !handlers.IsBuiltinCommand("addcommand") {
		t.Fatal("expected addcommand to be marked built-in")
	}
	if err := registerCustomCommandRecord(&db.CustomCommandRecord{Name: "addcommand", Kind: "text", Body: "hijack"}); err == nil {
		t.Fatal("expected overwriting built-in command addcommand to fail")
	}

	// Save & auto-load a custom JS command.
	rec := &db.CustomCommandRecord{
		Name:      "myrolltest",
		Kind:      "js",
		Category:  "games",
		Body:      `const prev = parseInt(kv.get("hits") || "0", 10); kv.set("hits", String(prev + 1)); "hits=" + (prev + 1);`,
		CreatedBy: "628111111111",
	}
	if err := botStore.SaveCustomCommand(rec); err != nil {
		t.Fatalf("SaveCustomCommand: %v", err)
	}
	if loaded := LoadCustomCommands(); loaded != 1 {
		t.Fatalf("expected LoadCustomCommands() == 1, got %d", loaded)
	}
	if _, ok := handlers.Commands["myrolltest"]; !ok {
		t.Fatal("expected custom command myrolltest to be registered in handlers.Commands")
	}

	// Execute JS against SQLite KV store twice to verify persistence across runs.
	dummyMsg := &events.Message{
		Info: waTypes.MessageInfo{
			PushName: "Tester",
			MessageSource: waTypes.MessageSource{
				Chat:   waTypes.NewJID("628111111111", waTypes.DefaultUserServer),
				Sender: waTypes.NewJID("628111111111", waTypes.DefaultUserServer),
			},
		},
	}
	if err := runCustomJS(rec, nil, dummyMsg, []string{"arg1"}); err != nil {
		t.Fatalf("runCustomJS #1: %v", err)
	}
	if err := runCustomJS(rec, nil, dummyMsg, []string{"arg2"}); err != nil {
		t.Fatalf("runCustomJS #2: %v", err)
	}
	if got, ok := botStore.GetCustomKV("myrolltest", "hits"); !ok || got != "2" {
		t.Fatalf("expected persistent kv hits='2', got (%q, %v)", got, ok)
	}

	// Delete & unregister cleanly.
	if err := botStore.DeleteCustomCommand("myrolltest"); err != nil {
		t.Fatalf("DeleteCustomCommand: %v", err)
	}
	handlers.UnregisterCustomCommand("myrolltest")
	if _, ok := handlers.Commands["myrolltest"]; ok {
		t.Fatal("expected myrolltest to be unregistered after delete")
	}
	if _, ok := botStore.GetCustomKV("myrolltest", "hits"); ok {
		t.Fatal("expected KV entries to be cleaned up on DeleteCustomCommand")
	}
}

func TestCustomCommandFlagsTemplateAndJSONPath(t *testing.T) {
	owner, grp, adm, cat, rest := parseCustomFlags("--owner --group --cat=fun Halo {name}!")
	if !owner || !grp || adm || cat != "games" || rest != "Halo {name}!" {
		t.Fatalf("unexpected parseCustomFlags: owner=%v grp=%v adm=%v cat=%q rest=%q", owner, grp, adm, cat, rest)
	}

	dummyMsg := &events.Message{
		Info: waTypes.MessageInfo{
			PushName: "Okihann",
			MessageSource: waTypes.MessageSource{
				Sender: waTypes.NewJID("628999778909", waTypes.DefaultUserServer),
			},
		},
	}
	txt, btns, mentions := renderCustomTemplate("Hi {name} ({arg1}) {mention}! [btn:Menu|.help] [btn:Ping|.ping]", nil, dummyMsg, []string{"world second"})
	if !strings.Contains(txt, "Hi Okihann (world) @628999778909!") {
		t.Fatalf("unexpected rendered template: %q", txt)
	}
	if len(btns) != 2 || btns[0].Text != "Menu" || btns[0].ID != ".help" {
		t.Fatalf("unexpected inline buttons: %+v", btns)
	}
	if len(mentions) != 1 || mentions[0] != "628999778909@s.whatsapp.net" {
		t.Fatalf("unexpected mentions: %+v", mentions)
	}

	var doc any
	if err := json.Unmarshal([]byte(`{"data":{"items":[{"quote":"Go is fast!"}]}}`), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	val, ok := extractJSONPath(doc, "$.data.items[0].quote")
	if !ok || formatJSONValue(val) != "Go is fast!" {
		t.Fatalf("unexpected extractJSONPath result: (%v, %v)", val, ok)
	}
}

func TestCustomJSInfiniteLoopInterrupted(t *testing.T) {
	// Verify the Goja interrupt watchdog catches infinite loops cleanly.
	rec := &db.CustomCommandRecord{
		Name: "looptest",
		Kind: "js",
		Body: `for(;;) {}`,
	}
	// Run with a quick synthetic check by spawning with normal watchdog?
	// 10s is too slow for short tests; verify stripCodeFence + syntax compile here
	// and skip the 10s loop test under -short.
	if got := stripCodeFence("```js\nreply('ok');\n```"); got != "reply('ok');" {
		t.Fatalf("stripCodeFence failed: %q", got)
	}
	if testing.Short() {
		return
	}
	start := time.Now()
	err := runCustomJS(rec, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error from infinite loop, got %v in %v", err, time.Since(start))
	}
}
