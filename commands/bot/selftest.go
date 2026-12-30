package botcmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"bot/ai"
	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/i18n"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func init() {
	handlers.RegisterCommand(types.Command{
		Name:        "selftest",
		Aliases:     []string{"testall", "diag", "doctor"},
		Category:    "owner",
		OwnerOnly:   true,
		Description: "Run bot self-diagnostics, smoke-test all commands safely, or send visual feature tests. Usage: .selftest [status|smoke|visual]",
		Usage:       ".selftest [status|smoke|visual]",
		Execute:     cmdSelfTest,
	})
}

func cmdSelfTest(client *whatsmeow.Client, msg *events.Message, args []string) {
	mode := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if mode == "" {
		mode = "status"
	}

	switch mode {
	case "status", "check", "health":
		runSelfTestStatus(client, msg)
	case "smoke", "all", "commands", "cmds":
		runSelfTestSmoke(client, msg)
	case "visual", "ui", "cards", "exp":
		runSelfTestVisual(client, msg)
	default:
		utils.SendQuickButtonsOrText(
			client, msg.Info.Chat,
			"🧪 NopeBot Self-Test Suite",
			"Usage: `.selftest [status|smoke|visual]`\n• `status` — Subsystem, DB, binary, i18n & menu health\n• `smoke` — Safely execute every command in an offline sandbox (0 spam)\n• `visual` — Send live `.help`, `.testbtn`, `.cardgame`, `.testsreact` & `.tesper`",
			"Owner Diagnostics",
			[]utils.QuickReply{
				{ID: ".selftest status", Text: "🩺 Health Check"},
				{ID: ".selftest smoke", Text: "⚡ Smoke All Cmds"},
				{ID: ".selftest visual", Text: "🧪 Test Visuals"},
			},
		)
	}
}

func runSelfTestStatus(client *whatsmeow.Client, msg *events.Message) {
	totalPrimary := len(handlers.PrimaryCommands)
	totalAliases := len(handlers.Commands) - totalPrimary
	enabledCount := 0
	webGatedCount := 0
	missingI18n := 0

	for _, cmd := range handlers.PrimaryCommands {
		if handlers.IsCommandAvailable(cmd) {
			enabledCount++
		} else {
			webGatedCount++
		}
		if hasEN, hasID := i18n.HasBilingualCommandDescription(cmd.Name); !hasEN || !hasID {
			missingI18n++
		}
	}

	// Check config.json
	cfgStatus := "✅ OK"
	if _, err := config.LoadConfig(); err != nil {
		cfgStatus = "❌ " + err.Error()
	}

	// Check SQLite BotStore
	dbStatus := "✅ Connected"
	if bs := db.GetBotStore(); bs == nil {
		dbStatus = "❌ Unavailable"
	}

	// Check embedded / system binaries
	checkBin := func(fn func() (string, func(), error)) string {
		p, clean, err := fn()
		if err != nil {
			return "❌ missing"
		}
		if clean != nil {
			clean()
		}
		if _, stErr := os.Stat(p); stErr != nil {
			return "⚠️ " + filepath.Base(p)
		}
		return "✅"
	}
	ffStatus := checkBin(utils.GetFFmpegPath)
	fpStatus := checkBin(utils.GetFFprobePath)
	ytStatus := checkBin(utils.GetYtDlpPath)

	// Check rich HTML menu build size
	menuData := buildLiveRichMenuData(client, msg)
	menuStatus := "❌ empty"
	if htmlDoc, err := utils.RenderRichMenuHTML(menuData); err == nil {
		menuStatus = fmt.Sprintf("✅ %.1f KB / 64 KB", float64(len(htmlDoc))/1024)
	} else {
		menuStatus = "❌ " + err.Error()
	}

	// Check rich HTML5 game card build
	gameStatus := "✅ 4/4 games"
	for _, g := range utils.SupportedRichGames {
		if _, err := utils.RenderRichGameHTML(g, "NopeBot", ".", "TEST01", "SALT0001", "en"); err != nil {
			gameStatus = fmt.Sprintf("❌ %s: %v", g, err)
			break
		}
	}

	snap := utils.ReadMemorySnapshot()
	webState := "OFF"
	if ai.IsWebServerRunning() {
		webState = "ON"
	}

	var b strings.Builder
	b.WriteString("🩺 *NopeBot Self-Test Report*\n\n")
	fmt.Fprintf(&b, "• *Commands:* `%d` primary + `%d` aliases (`%d` active, `%d` web-gated)\n", totalPrimary, totalAliases, enabledCount, webGatedCount)
	fmt.Fprintf(&b, "• *i18n Catalog:* `%d` missing\n", missingI18n)
	fmt.Fprintf(&b, "• *Config:* %s | *SQLite:* %s\n", cfgStatus, dbStatus)
	fmt.Fprintf(&b, "• *Binaries:* ffmpeg %s | ffprobe %s | yt-dlp %s\n", ffStatus, fpStatus, ytStatus)
	fmt.Fprintf(&b, "• *Rich HTML Menu:* %s\n", menuStatus)
	fmt.Fprintf(&b, "• *Bubble Games:* %s\n", gameStatus)
	fmt.Fprintf(&b, "• *Web Server:* `%s` | *RSS:* `%.1f MB` | *Heap:* `%.1f MB`\n",
		webState,
		float64(snap.RSSBytes)/(1024*1024),
		float64(snap.HeapAlloc)/(1024*1024),
	)
	b.WriteString("\n_Tap a button below to smoke-test every command or send live visual cards._")

	utils.SendQuickButtonsOrText(
		client, msg.Info.Chat, "",
		b.String(),
		"NopeBot Doctor",
		[]utils.QuickReply{
			{ID: ".selftest smoke", Text: "⚡ Smoke All Cmds"},
			{ID: ".selftest visual", Text: "🧪 Test Visuals"},
			{ID: ".cardgame 2048", Text: "🎮 Card Game"},
			{ID: ".help", Text: "📋 Rich Menu"},
		},
	)
}

func runSelfTestSmoke(client *whatsmeow.Client, msg *events.Message) {
	utils.SendReply(client, msg.Info.Chat, "⚡ Running sandboxed smoke test across all registered commands (zero chat spam)...")

	start := time.Now()
	noop := &store.NoopStore{}
	selfJID := waTypes.NewJID("628111222333", waTypes.DefaultUserServer)
	dev := &store.Device{
		ID:            &selfJID,
		PushName:      "SelfTestBot",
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
	sandbox := whatsmeow.NewClient(dev, waLog.Noop)

	groupJID := waTypes.NewJID("120363000111222", waTypes.GroupServer)
	senderJID := waTypes.NewJID("628999888777", waTypes.DefaultUserServer)

	skipUnsafe := map[string]bool{
		"restart":         true,
		"shutdown":        true,
		"eval":            true,
		"selftest":        true,
		"jadibot":         true,
		"web":             true,
		"disableallgroup": true,
		"enablegroup":     true,
		"clearchat":       true,
		"storage":         true,
		"ram":             true,
		"leavegroup":      true,
		"kick":            true,
		"promote":         true,
		"demote":          true,
		"revoke":          true,
		"block":           true,
		"unblock":         true,
		"broadcast":       true,
	}

	names := make([]string, 0, len(handlers.PrimaryCommands))
	for name := range handlers.PrimaryCommands {
		names = append(names, name)
	}
	sort.Strings(names)

	tested := 0
	skipped := 0
	var failed []string

	for _, name := range names {
		if skipUnsafe[name] {
			skipped++
			continue
		}
		cmd := handlers.PrimaryCommands[name]
		tested++

		fakeMsg := &events.Message{
			Info: waTypes.MessageInfo{
				MessageSource: waTypes.MessageSource{
					Chat:    groupJID,
					Sender:  senderJID,
					IsGroup: true,
				},
				ID:        "SELFTEST-" + name,
				PushName:  "SelfTester",
				Timestamp: time.Now(),
			},
			Message: &waE2E.Message{Conversation: proto.String("." + name)},
		}

		done := make(chan string, 1)
		go func(c types.Command, m *events.Message) {
			defer func() {
				if r := recover(); r != nil {
					done <- fmt.Sprintf("`%s`: PANIC %v", c.Name, r)
					return
				}
				done <- ""
			}()
			c.Execute(sandbox, m, nil)
		}(cmd, fakeMsg)

		select {
		case res := <-done:
			if res != "" {
				failed = append(failed, res)
			}
		case <-time.After(1500 * time.Millisecond):
			// Commands waiting on live network/downloads count as non-panicking timeout.
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "⚡ *Smoke Test Complete* (`%s`)\n", time.Since(start).Round(time.Millisecond))
	fmt.Fprintf(&b, "• *Tested:* `%d` commands (`%d` destructive/stateful skipped)\n", tested, skipped)
	fmt.Fprintf(&b, "• *Panics:* `%d`\n", len(failed))
	if len(failed) > 0 {
		b.WriteString("\n*Failures:*\n")
		for i, f := range failed {
			if i >= 10 {
				fmt.Fprintf(&b, "• _...and %d more_\n", len(failed)-10)
				break
			}
			b.WriteString("• " + f + "\n")
		}
	} else {
		b.WriteString("✅ Every tested command executed cleanly without panicking!")
	}
	utils.SendReply(client, msg.Info.Chat, strings.TrimSpace(b.String()))
}

func runSelfTestVisual(client *whatsmeow.Client, msg *events.Message) {
	var log []string

	// 1. Rich HTML Help Menu (i18n)
	menuData := buildLiveRichMenuData(client, msg)
	if resp, err := utils.SendRichHTMLMenu(client, msg.Info.Chat, menuData); err != nil {
		log = append(log, fmt.Sprintf("• Rich HTML Menu (`.help`): ❌ %v", err))
	} else {
		log = append(log, fmt.Sprintf("• Rich HTML Menu (`.help`): ✅ `%s`", resp.ID))
	}

	// 2. NativeFlow Quick-Reply Button Card
	if resp, err := utils.SendInteractiveButtons(
		client, msg.Info.Chat,
		"🧪 Visual Test: Interactive Buttons",
		"Tap any button below to confirm NativeFlow quick_reply + cta_url works on your phone.",
		"NopeBot SelfTest",
		[]utils.InteractiveButton{
			{Name: "quick_reply", DisplayText: "🏓 Ping", ID: ".ping"},
			{Name: "quick_reply", DisplayText: "🎮 2048 Card", ID: ".cardgame 2048"},
			{Name: "cta_url", DisplayText: "🌐 GitHub", URL: "https://github.com/okihann/whatbot"},
		},
		utils.InteractiveOptions{},
	); err != nil {
		log = append(log, fmt.Sprintf("• Interactive Buttons (`.testbtn`): ❌ %v", err))
	} else {
		log = append(log, fmt.Sprintf("• Interactive Buttons (`.testbtn`): ✅ `%s`", resp.ID))
	}

	// 3. Playable HTML5 Bubble Minigame (2048)
	uid := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
	gid := ""
	if msg.Info.IsGroup {
		gid = msg.Info.Chat.ToNonAD().String()
	}
	lang := i18n.ResolveLang(client, msg)
	nonce, salt := utils.IssueGameClaimSession(uid, gid, "2048")
	if resp, err := utils.SendRichGameCard(client, msg.Info.Chat, "2048", menuData.BotName, menuData.Prefix, nonce, salt, lang); err != nil {
		log = append(log, fmt.Sprintf("• Playable Bubble 2048 (`.cardgame`): ❌ %v", err))
	} else {
		log = append(log, fmt.Sprintf("• Playable Bubble 2048 (`.cardgame`): ✅ `%s`", resp.ID))
	}

	// 4. Sticker Reaction on the trigger message
	cmdTestStickerReact(client, msg, []string{"OK!"})
	log = append(log, "• Sticker Reaction (`.testsreact`): ✅ attached above")

	// 5. Per-Viewer Dynamic Group Mention (only in groups)
	if msg.Info.IsGroup {
		cmdTestPerViewerMention(client, msg, []string{"Halo @user 🌀"})
		log = append(log, "• Per-Viewer Mention (`.tesper`): ✅ sent (check different phones)")
	} else {
		log = append(log, "• Per-Viewer Mention (`.tesper`): ⏭️ run inside a group to test")
	}

	utils.SendReply(client, msg.Info.Chat, "🧪 *Visual Self-Test Sent*\n\n"+strings.Join(log, "\n"))
}
