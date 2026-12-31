//go:build ignore

// =============================================================================
//  NOPEBOT COMMAND TEMPLATE & DEVELOPER GUIDE
// =============================================================================
//
//  This file is a copy-paste starter template + inline documentation for adding
//  your own commands to NopeBot (Whatsmeow / Go).
//
//  Because of the `//go:build ignore` tag above, Go ignores this template file
//  during normal builds so it never pollutes your live bot's command list.
//
//  TIP: Want to add a command LIVE from WhatsApp chat without compiling Go?
//       Run `.addcommand docs` in WhatsApp! It supports text templates + buttons,
//       media/sticker replies, HTTP/JSON API commands, and sandboxed JavaScript
//       (Goja ES6) persisted in SQLite with zero restart!
//
// -----------------------------------------------------------------------------
//  QUICK START: HOW TO ADD A NEW COMMAND IN 3 STEPS
// -----------------------------------------------------------------------------
//
//  OPTION A — Add to an EXISTING category package (easiest, no main.go edit):
//    1. Copy this file into an existing folder, e.g.:
//         commands/general/mycmd.go      (change `package templatecmd` -> `package general`)
//         commands/fun/mycmd.go          (-> `package fun`)
//         commands/tools/mycmd.go        (-> `package tools`)
//         commands/groupadmin/mycmd.go   (-> `package groupadmin`)
//         commands/owner/mycmd.go        (-> `package owner`)
//         commands/bot/mycmd.go          (-> `package botcmd`)
//    2. DELETE the `//go:build ignore` line at the very top of your copied file!
//    3. Add an English & Indonesian description for your command name in:
//         i18n/commands.go  (inside `commandDescriptions` map)
//       so `.help` / `.menu` shows it in both EN & ID and unit tests pass!
//
//  OPTION B — Create a BRAND-NEW command folder (e.g. `commands/myplugin/`):
//    1. Copy this file to `commands/myplugin/myplugin.go`, remove `//go:build ignore`,
//       and set `package myplugin`.
//    2. Add a blank import in `main.go` (alphabetical inside the import block):
//         _ "bot/commands/myplugin"
//    3. Add your command's EN/ID description in `i18n/commands.go`.
//
//  TEST YOUR COMMAND BEFORE PUSHING:
//    go test -short ./...
//    (Checks: no alias collisions, all commands have EN+ID descriptions, builds cleanly!)
//    Note: if `utils/bin/` is empty locally, run:
//      mkdir -p utils/bin && touch utils/bin/ffmpeg utils/bin/ffprobe utils/bin/yt-dlp utils/bin/shazam-cli
//      go test -short ./...
//      rm -rf utils/bin
//
// -----------------------------------------------------------------------------
//  ALL 9 CANONICAL CATEGORIES (use these in `Category:` — or `i18n.Cat*`)
// -----------------------------------------------------------------------------
//    "general"  (i18n.CatGeneral) -> General & Profile
//    "media"    (i18n.CatMedia)   -> Downloader & Media (dl, yt, sticker, audiofx)
//    "tools"    (i18n.CatTools)   -> Tools & Search
//    "games"    (i18n.CatGames)   -> Games & Fun (chat games, minigames, fun)
//    "rpg"      (i18n.CatRPG)     -> Coinsteel Empire RPG
//    "market"   (i18n.CatMarket)  -> Market & Trading
//    "anime"    (i18n.CatAnime)   -> Anime & Manga
//    "group"    (i18n.CatGroup)   -> Group Admin & Group Security
//    "owner"    (i18n.CatOwner)   -> Owner & Bot Control (hidden from non-owners)
//
//  Note: Setting `OwnerOnly: true` automatically moves a command to `"owner"`.
//
// -----------------------------------------------------------------------------
//  `types.Command` FIELDS REFERENCE
// -----------------------------------------------------------------------------
//    Name        string   // Required. Lowercase primary name without prefix (e.g. "hello")
//    Aliases     []string // Optional. Extra trigger names (must not collide with existing ones!)
//    Category    string   // Required. One of the 9 categories above (e.g. i18n.CatGeneral)
//    Description string   // Fallback English description (add EN+ID in i18n/commands.go too)
//    Usage       string   // Usage string shown in `.help <cmd>` (e.g. ".hello <name>")
//    GroupOnly   bool     // True = command only works inside groups (blocked in DM)
//    AdminOnly   bool     // True = requires WhatsApp Group Admin (or Bot Owner)
//    BotAdmin    bool     // True = requires the BOT itself to be a Group Admin
//    OwnerOnly   bool     // True = restricted to global owners / linked bot tenant owner
//    NSFW        bool     // True = blocked unless group/tenant NSFW flag is enabled
//    RequiresWeb bool     // True = auto-disabled whenever `.web off`, auto-enabled on `.web on`
//    Execute     func(client *whatsmeow.Client, msg *events.Message, args []string)
//
//  IMPORTANT NOTE ABOUT `args`:
//    `handlers.HandleCommand` passes everything after the command name as a SINGLE
//    element: `args = []string{"everything after the command"}` (or empty slice if
//    no arguments were passed).
//    -> Use `raw := strings.TrimSpace(strings.Join(args, " "))` for full text.
//    -> Use `fields := strings.Fields(raw)` for space-separated words.
//    -> Use `parts := strings.Split(raw, "|")` for pipe-separated arguments.
//
// -----------------------------------------------------------------------------
//  USEFUL BUILT-IN HELPERS CHEAT SHEET
// -----------------------------------------------------------------------------
//  Messaging & Buttons (`bot/utils`):
//    utils.SendReply(client, chatJID, "text")
//    utils.SendMentionReply(client, chatJID, "Hi @628xxx!", []string{"628xxx@s.whatsapp.net"})
//    utils.SendQuickButtonsOrText(client, chatJID, "Title", "Body", "Footer", []utils.QuickReply{...})
//    utils.SendInteractiveButtonsOrText(client, chatJID, "Title", "Body", "Footer", []utils.InteractiveButton{...})
//    utils.SendSingleSelectOrText(client, chatJID, "Title", "Body", "Footer", "ButtonLabel", sections, extraBtns)
//    utils.SendImageData(ctx, client, chatJID, bytes, "image/jpeg", "caption")
//    utils.SendVideoData(ctx, client, chatJID, bytes, "caption", seconds, thumbJPEG)
//    utils.SendAudioData(ctx, client, chatJID, bytes, "audio/mpeg", seconds, isVoiceNotePTT)
//    utils.SendDocumentData(ctx, client, chatJID, bytes, "application/pdf", "file.pdf", "caption")
//    utils.SendSticker(ctx, client, chatJID, webpBytes, isAnimated, quotedMsg)
//    client.SendMessage(ctx, chatJID, client.BuildReaction(chatJID, msg.Info.Sender, msg.Info.ID, "✅"))
//
//  Media & Targets (`bot/utils`):
//    mediaMsg := utils.ExtractQuotedOrOwnMessage(msg) // gets media from current msg OR replied msg
//    data, mediaType, mime, err := utils.DownloadMedia(ctx, client, mediaMsg)
//    targets := utils.ExtractTargetJIDs(msg, args)    // extracts @mentions, quoted sender, or phone args
//    phone := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt) // LID-safe phone!
//    groupJID, ok := utils.NormalizeGroupJID(raw, true) // parses "120363...@g.us" or bare "120363..."
//
//  Permissions & Prefix (`bot/handlers`, `bot/config`):
//    conf, _ := config.LoadConfig()
//    isOwner := handlers.IsBotOrTenantOwner(client, msg, conf)
//    isAdmin, isBotAdmin := handlers.IsMessageGroupAdmin(client, msg) // LID-safe!
//    lang := i18n.ResolveLang(client, msg)                            // "id" or "en"
//
//  SQLite Persistence (`bot/databases`):
//    store := db.GetBotStore()
//    u, _ := store.GetUser(phone)          // u.Balance, u.XP, u.Level, u.Name, u.Lang...
//    _ = store.SaveUser(u)
//    gcfg, _ := store.GetGroupConfig(groupJID)
//    _ = store.SaveGroupConfig(gcfg)
//
//  Optional Event Hooks (register inside `init()`):
//    handlers.RegisterInteractiveSessionHandler(func(c *whatsmeow.Client, m *events.Message) bool)
//    handlers.RegisterReactionHandler(func(c *whatsmeow.Client, m *events.Message) bool)
//    handlers.RegisterMessageMiddleware(func(c *whatsmeow.Client, m *events.Message) bool)
//    handlers.RegisterGroupParticipantHandler(func(c *whatsmeow.Client, evt *events.GroupInfo))
//
// =============================================================================

package templatecmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/i18n"
	"bot/session"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

const myPickerSessionType = "mycmd_picker"

type myPickerState struct {
	Items []string
}

// init() runs automatically at bot startup and registers all commands/hooks in this file.
func init() {
	cmds := []types.Command{
		// EXAMPLE 1: Basic text + buttons + i18n command
		{
			Name:        "hello",
			Aliases:     []string{"hi", "greet"},
			Category:    i18n.CatGeneral,
			Description: "Say hello with interactive buttons. Usage: .hello [name]",
			Usage:       ".hello [name]",
			Execute:     cmdHello,
		},

		// EXAMPLE 2: Interactive dropdown menu + numbered reply fallback
		{
			Name:        "mypicker",
			Category:    i18n.CatTools,
			Description: "Example interactive dropdown list menu. Usage: .mypicker",
			Usage:       ".mypicker",
			Execute:     cmdMyPicker,
		},

		// EXAMPLE 3: Media command (works on attached OR replied image/video)
		{
			Name:        "mediainfo",
			Category:    i18n.CatMedia,
			Description: "Inspect size & MIME type of an attached or replied media. Usage: reply with .mediainfo",
			Usage:       ".mediainfo (reply to media)",
			Execute:     cmdMediaInfo,
		},

		// EXAMPLE 4: Group + mentions + SQLite BotStore persistence
		{
			Name:        "kudos",
			Category:    i18n.CatGeneral,
			GroupOnly:   true, // Only allowed in groups
			Description: "Give +10 XP kudos to a mentioned/replied member. Usage: .kudos @user",
			Usage:       ".kudos @user",
			Execute:     cmdKudos,
		},
	}

	for _, c := range cmds {
		handlers.RegisterCommand(c)
	}

	// Register interactive reply handler (only needed if you use session.StoreInteractiveSession).
	handlers.RegisterInteractiveSessionHandler(handleMyPickerReply)
}

// =============================================================================
//  EXAMPLE 1: Simple Command + Active Prefix + NativeFlow Buttons + Reaction
// =============================================================================
func cmdHello(client *whatsmeow.Client, msg *events.Message, args []string) {
	// Always guard against nil client so `.selftest smoke` (offline test) never panics!
	if client == nil {
		return
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	if raw == "" {
		raw = strings.TrimSpace(msg.Info.PushName)
	}
	if raw == "" {
		raw = "Friend"
	}

	// Detect user/group language ("id" or "en") and active prefix.
	lang := i18n.ResolveLang(client, msg)
	prefix := "."
	if conf, err := config.LoadConfig(); err == nil && conf != nil && conf.Settings.Prefix != "" {
		prefix = conf.Settings.Prefix
	}

	// Optional: react to the user's message with an emoji.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = client.SendMessage(ctx, msg.Info.Chat, client.BuildReaction(msg.Info.Chat, msg.Info.Sender, msg.Info.ID, "👋"))

	body := fmt.Sprintf("Hello, *%s*! 👋\nLanguage: `%s`", raw, lang)
	if lang == i18n.LangID {
		body = fmt.Sprintf("Halo, *%s*! 👋\nBahasa: `%s`", raw, lang)
	}

	// Sends tappable NativeFlow buttons and falls back to clean text automatically if needed.
	// Tapping a button with ID `prefix + "help"` automatically runs that command!
	_, _ = utils.SendQuickButtonsOrText(
		client,
		msg.Info.Chat,
		"✨ Greeting",
		body,
		"NopeBot Template",
		[]utils.QuickReply{
			{ID: prefix + "help", Text: "📋 Open Menu"},
			{ID: prefix + "mypicker", Text: "🗂️ Open Picker"},
		},
	)
}

// =============================================================================
//  EXAMPLE 2: Interactive Dropdown Menu (`single_select`) + Reply Session
// =============================================================================
func cmdMyPicker(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil {
		return
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	if strings.HasPrefix(strings.ToLower(raw), "pick ") {
		chosen := strings.TrimSpace(raw[5:])
		// Example using cta_copy + quick_reply buttons together:
		_, _ = utils.SendInteractiveButtonsOrText(
			client,
			msg.Info.Chat,
			"✅ Item Selected",
			fmt.Sprintf("You picked: *%s*", chosen),
			"NopeBot Template",
			[]utils.InteractiveButton{
				{Name: "cta_copy", DisplayText: "📋 Copy Value", ID: "copy_val", CopyCode: chosen},
				{Name: "quick_reply", DisplayText: "🔄 Pick Again", ID: ".mypicker"},
			},
		)
		return
	}

	items := []string{"Alpha", "Beta", "Gamma"}
	rows := make([]utils.SelectRow, 0, len(items))
	for i, item := range items {
		rows = append(rows, utils.SelectRow{
			Title:       fmt.Sprintf("%d. %s", i+1, item),
			Description: "Tap to select " + item,
			ID:          ".mypicker pick " + item, // Auto-invokes cmdMyPicker with "pick <item>"!
		})
	}

	resp, err := utils.SendSingleSelectOrText(
		client,
		msg.Info.Chat,
		"🗂️ Interactive Picker",
		"Tap the button below to choose an item, or reply with `1`, `2`, or `3`.",
		"NopeBot Template",
		"📋 Choose Item",
		[]utils.SelectSection{{Title: "Available Options", Rows: rows}},
		nil,
	)

	// Also store a reply session so replying with "1", "2", or "3" works even on text fallback!
	if err == nil && resp.ID != "" {
		session.StoreInteractiveSession(resp.ID, &session.InteractiveSession{
			Type:   myPickerSessionType,
			UserID: msg.Info.Sender.ToNonAD().String(),
			Data:   &myPickerState{Items: items},
		})
	}
}

func handleMyPickerReply(client *whatsmeow.Client, msg *events.Message) bool {
	ctxInfo := utils.ExtractContextInfo(msg.Message)
	if ctxInfo == nil || ctxInfo.StanzaID == nil {
		return false
	}
	sess, ok := session.GetInteractiveSession(ctxInfo.GetStanzaID())
	if !ok || sess.Type != myPickerSessionType {
		return false
	}
	st, ok := sess.Data.(*myPickerState)
	if !ok {
		return false
	}

	choice, err := strconv.Atoi(strings.TrimSpace(utils.GetTextFromMessage(msg.Message)))
	if err != nil || choice < 1 || choice > len(st.Items) {
		return false
	}

	session.ResetSessionTimer(ctxInfo.GetStanzaID())
	_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ You replied with #%d: *%s*", choice, st.Items[choice-1]))
	return true // Return true so HandleCommand stops further processing for this reply.
}

// =============================================================================
//  EXAMPLE 3: Downloading Attached or Replied Media (Image / Video / Audio / Doc)
// =============================================================================
func cmdMediaInfo(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil {
		return
	}

	// Checks the current message first, then falls back to the quoted/replied message.
	targetMsg := utils.ExtractQuotedOrOwnMessage(msg)
	if targetMsg == nil || !utils.HasDownloadableMedia(targetMsg) {
		_, _ = utils.SendReply(client, msg.Info.Chat, "📎 Send or reply to an image, video, audio, sticker, or document with `.mediainfo`.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	data, mediaType, mime, err := utils.DownloadMedia(ctx, client, targetMsg)
	if err != nil {
		_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to download media: %v", err))
		return
	}

	_, _ = utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"📦 *Media Info*\n• Type: `%s`\n• MIME: `%s`\n• Size: `%.1f KB`",
		mediaType, mime, float64(len(data))/1024.0,
	))
}

// =============================================================================
//  EXAMPLE 4: Group Mentions + LID-Safe User Lookup + SQLite BotStore
// =============================================================================
func cmdKudos(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil {
		return
	}

	// Extracts mentioned users, quoted sender, or phone numbers passed in args.
	targets := utils.ExtractTargetJIDs(msg, args)
	if len(targets) == 0 {
		_, _ = utils.SendReply(client, msg.Info.Chat, "Usage: mention or reply to someone with `.kudos @user`.")
		return
	}

	target := targets[0].ToNonAD()
	store := db.GetBotStore()
	if store != nil {
		// Always normalize user keys to phone numbers when saving user profiles.
		targetPhone := utils.ResolvePhoneNumber(client, target, target)
		if targetPhone != "" {
			if u, err := store.GetUser(targetPhone); err == nil && u != nil {
				u.XP += 10
				_ = store.SaveUser(u)
			}
		}
	}

	// Mention the target cleanly in the reply.
	_, _ = utils.SendMentionReply(
		client,
		msg.Info.Chat,
		fmt.Sprintf("🌟 Kudos to @%s! (+10 XP)", target.User),
		[]string{target.String()},
	)
}
