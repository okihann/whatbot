package botcmd

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bot/ai"
	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/i18n"
	"bot/pairing"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"rsc.io/qr"
)

func init() {
	// RejectCall / AnswerCall automatic event hook
	handlers.RegisterCallHandler(handleIncomingCall)

	cmds := []types.Command{
		{Name: "jadibot", Aliases: []string{"scanbot"}, Category: "owner", OwnerOnly: true, Description: "🔒 [Owner-Only] Queue a sequential Android Companion QR pairing slot for selling/linking a bot.", Usage: ".jadibot [label] [days]", Execute: cmdJadiBot},
		{Name: "lockjadibot", Category: "owner", OwnerOnly: true, Description: "Lock or unlock .jadibot (locked by default). Usage: .lockjadibot on|off", Execute: cmdLockJadiBot},
		{Name: "trackbot", Category: "owner", OwnerOnly: true, Description: "List all active linked bot tenants and sequential QR queue status.", Execute: cmdTrackBot},
		{Name: "bot", Aliases: []string{"botinfo", "botofficial"}, Category: "owner", OwnerOnly: true, Description: "Show bot runtime, Android Companion status, and SQLite WAL diagnostics.", Execute: cmdBotInfo},
		{Name: "botsettings", Category: "owner", OwnerOnly: true, Description: "Show current per-bot tenant settings.", Execute: cmdBotSettings},
		{Name: "selfmode", Category: "owner", OwnerOnly: true, Description: "Toggle self-mode (only owner can trigger commands). Usage: .selfmode on|off", Execute: cmdToggleTenantBool("self")},
		{Name: "groupmode", Category: "owner", OwnerOnly: true, Description: "Toggle group-only mode (ignore non-owner DMs). Usage: .groupmode on|off", Execute: cmdToggleTenantBool("group")},
		{Name: "autoread", Category: "owner", OwnerOnly: true, Description: "Toggle automatic read receipts. Usage: .autoread on|off", Execute: cmdToggleTenantBool("autoread")},
		{Name: "rejectcall", Category: "owner", OwnerOnly: true, Description: "Toggle automatic incoming call rejection. Usage: .rejectcall on|off", Execute: cmdToggleTenantBool("rejectcall")},
		{Name: "answercall", Category: "owner", OwnerOnly: true, Description: "Set auto-reply message sent when a call is rejected. Usage: .answercall <text|off>", Execute: cmdAnswerCall},
		{Name: "pacing", Category: "owner", OwnerOnly: true, Description: "Set per-chat command cooldown in ms. Usage: .pacing <ms>", Execute: cmdPacing},
		{Name: "nsfw", Category: "owner", OwnerOnly: true, Description: "Toggle NSFW command gate for this group or bot (Owner-Only). Usage: .nsfw on|off", Execute: cmdNSFW},
		{Name: "setbotname", Category: "owner", OwnerOnly: true, Description: "Set custom bot display name for this tenant. Usage: .setbotname <name>", Execute: cmdSetBotName},
		{Name: "setbotowner", Category: "owner", OwnerOnly: true, Description: "Set buyer/owner phone number for this tenant. Usage: .setbotowner <phone>", Execute: cmdSetBotOwner},
		{Name: "setpp", Category: "owner", OwnerOnly: true, Description: "Set bot profile picture (reply to an image).", Execute: cmdSetPP},
		{Name: "getprivacysetting", Category: "owner", OwnerOnly: true, Description: "Show WhatsApp privacy settings for this account.", Execute: cmdGetPrivacy},
		{Name: "setprivacy", Category: "owner", OwnerOnly: true, Description: "Update privacy setting. Usage: .setprivacy <groupadd|last|status|profile|readreceipts|online> <all|contacts|none|match_last_seen>", Execute: cmdSetPrivacy},
		{Name: "statuspost", Aliases: []string{"statusposttag"}, Category: "owner", OwnerOnly: true, Description: "Post a text or replied image/video to WhatsApp Status (Stories).", Execute: cmdStatusPost},
		{Name: "channelpost", Category: "owner", OwnerOnly: true, Description: "Post text to a WhatsApp Channel (Newsletter). Usage: .channelpost <channel_jid> <text>", Execute: cmdChannelPost},
		{Name: "listgroup", Category: "owner", OwnerOnly: true, Description: "List all joined WhatsApp groups.", Execute: cmdListGroup},
		{Name: "clearchat", Aliases: []string{"deletechat"}, Category: "owner", OwnerOnly: true, Description: "Clear local cached chat history for this chat.", Execute: cmdClearChat},
		{Name: "gostats", Category: "owner", OwnerOnly: true, Description: "Show Go runtime memory, goroutines, and GC stats.", Execute: cmdGoStats},
		{Name: "msgstats", Aliases: []string{"stats"}, Category: "owner", OwnerOnly: true, Description: "Show bot message/command throughput and SQLite WAL stats.", Execute: cmdMsgStats},
		{Name: "web", Aliases: []string{"website", "webui"}, Category: "owner", OwnerOnly: true, Description: "Toggle the web server (WhatsApp Web UI, Arcade, and API) on or off. Usage: .web [on|off|toggle|status]", Usage: ".web [on|off|toggle|status]", Execute: cmdWebServer},
		{Name: "storage", Aliases: []string{"disk", "cleanup"}, Category: "owner", OwnerOnly: true, Description: "Inspect disk usage or prune cached web media and old DB rows. Usage: .storage [status|clean|purge]", Usage: ".storage [status|clean|purge]", Execute: cmdStorage},
		{Name: "testbtn", Aliases: []string{"testbutton", "testbuttons"}, Category: "owner", OwnerOnly: true, Description: "Send an experimental NativeFlow interactive button test message. Usage: .testbtn [native|viewonce|v2|offer|bizbot|legacy|all]", Usage: ".testbtn [native|viewonce|v2|offer|bizbot|legacy|all]", Execute: cmdTestButtons},
		{Name: "testmenu", Aliases: []string{"testrich", "richmenu"}, Category: "owner", OwnerOnly: true, Description: "Send an experimental rich interactive menu with rich-fix (HTML/HTML2/Table/A2UI). Usage: .testmenu [html|html2|table|a2ui|all]", Usage: ".testmenu [html|html2|table|a2ui|all]", Execute: cmdTestMenu},
		{Name: "testsreact", Aliases: []string{"sreact", "stickerreact"}, Category: "owner", OwnerOnly: true, Description: "Test native WhatsApp sticker reactions (STICKER_ANNOTATION). Reply to a message or sticker. Usage: .testsreact [label|set]", Usage: ".testsreact [label|set]", Execute: cmdTestStickerReact},
		{Name: "tesper", Aliases: []string{"tasper", "testper", "testmention", "permention"}, Category: "owner", OwnerOnly: true, Description: "Test per-viewer dynamic group mentions (supports group ID from DM). Usage: .tesper [groupID |] [Halo @user]", Usage: ".tesper [groupID |] [Halo @user]", Execute: cmdTestPerViewerMention},
		{Name: "pm", Aliases: []string{"whisper", "bisik"}, Category: "general", Description: "Send a private whisper inside a group (supports group ID from DM). Usage: .pm [groupID |] <number|@tag> | <message>", Usage: ".pm [groupID |] <number|@tag> | <message>", Execute: cmdGroupWhisper},
		{Name: "ram", Aliases: []string{"freeram", "gc", "memclean"}, Category: "owner", OwnerOnly: true, Description: "Inspect RAM/RSS usage or run immediate memory cleanup. Usage: .ram [status|clean]", Usage: ".ram [status|clean]", Execute: cmdRAM},
	}
	for _, c := range cmds {
		handlers.RegisterCommand(c)
	}
}

func publicBaseURL() string {
	if dom := strings.TrimSpace(os.Getenv("NGROK_DOMAIN")); dom != "" {
		if !strings.HasPrefix(dom, "http") {
			return "https://" + dom
		}
		return strings.TrimRight(dom, "/")
	}
	port := ai.AppConfig.ServerPort
	if port == "" {
		port = ":8080"
	}
	return "http://localhost" + port
}

func tenantForClient(client *whatsmeow.Client) (*db.BotStore, *db.BotTenant) {
	store := db.GetBotStore()
	if store == nil || client == nil || client.Store == nil || client.Store.ID == nil {
		return store, nil
	}
	t, _ := store.GetTenant(client.Store.ID.ToNonAD().User)
	return store, t
}

func handleIncomingCall(client *whatsmeow.Client, evt *events.CallOffer) {
	if client == nil || evt == nil {
		return
	}
	_, tenant := tenantForClient(client)
	reject := tenant != nil && tenant.RejectCall
	if !reject {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = client.RejectCall(ctx, evt.CallCreator, evt.CallID)
	if tenant.AnswerCall != "" && evt.CallCreator.User != "" {
		_, _ = utils.SendReply(client, evt.CallCreator.ToNonAD(), tenant.AnswerCall)
	}
}

func cmdLockJadiBot(client *whatsmeow.Client, msg *events.Message, args []string) {
	store, t := tenantForClient(client)
	if store == nil || t == nil {
		utils.SendReply(client, msg.Info.Chat, "⚠️ BotStore unavailable.")
		return
	}
	arg := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	switch arg {
	case "on", "lock", "1", "true":
		t.JadiBotLocked = true
	case "off", "unlock", "0", "false":
		t.JadiBotLocked = false
	default:
		t.JadiBotLocked = !t.JadiBotLocked
	}
	_ = store.SaveTenant(t)
	if t.JadiBotLocked {
		utils.SendReply(client, msg.Info.Chat, "🔒 `.jadibot` is now *LOCKED* (owner-only).")
	} else {
		utils.SendReply(client, msg.Info.Chat, "🔓 `.jadibot` lock flag set to *UNLOCKED* (still owner-restricted unless opened).")
	}
}

func cmdJadiBot(client *whatsmeow.Client, msg *events.Message, args []string) {
	conf, _ := config.LoadConfig()
	if !handlers.IsBotOrTenantOwner(client, msg, conf) {
		utils.SendReply(client, msg.Info.Chat, i18n.TMsg(client, msg, "err.jadibot_locked"))
		return
	}

	q := pairing.DefaultQueue()
	if q == nil {
		utils.SendReply(client, msg.Info.Chat, "⚠️ Sequential QR pairing queue is not initialized.")
		return
	}
	label := strings.TrimSpace(msg.Info.PushName)
	days := 0
	if len(args) > 0 {
		fields := strings.Fields(args[0])
		if len(fields) > 0 {
			if n, err := strconv.Atoi(fields[len(fields)-1]); err == nil && n >= 0 {
				days = n
				fields = fields[:len(fields)-1]
			}
			if len(fields) > 0 {
				label = strings.Join(fields, " ")
			}
		}
	}
	if label == "" {
		label = "Buyer Bot"
	}
	buyerPhone := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
	chatJID := msg.Info.Chat

	var pairToken string
	ticket, err := q.Enqueue(pairing.EnqueueRequest{
		Label:        label,
		BuyerJID:     buyerPhone,
		DurationDays: days,
		OnQR: func(code string) {
			encoded, encErr := qr.Encode(code, qr.L)
			if encErr != nil {
				return
			}
			caption := fmt.Sprintf("📱 *Sequential QR Pairing (%s)*\nScan with WhatsApp → Linked Devices within 90s.", label)
			if ai.IsWebServerRunning() {
				caption += fmt.Sprintf("\nWeb link: %s/pair/%s", publicBaseURL(), pairToken)
			}
			_, _ = utils.SendImageData(context.Background(), client, chatJID, encoded.PNG(), "image/png", caption)
		},
		OnDone: func(t pairing.Ticket) {
			switch t.Status {
			case pairing.StatusConnected:
				_, _ = utils.SendReply(client, chatJID, fmt.Sprintf("✅ *Bot Linked!* Account `%s` is now active in Android Companion mode (View-Once ready).", t.AccountID))
			case pairing.StatusExpired:
				_, _ = utils.SendReply(client, chatJID, "⏰ QR pairing slot timed out. Run `.jadibot` again to re-enter the sequential queue.")
			default:
				_, _ = utils.SendReply(client, chatJID, fmt.Sprintf("⚠️ Pairing ended with status `%s`: %s", t.Status, t.ErrorMsg))
			}
		},
	})
	if err != nil {
		utils.SendReply(client, chatJID, "❌ Failed to queue pairing slot: "+err.Error())
		return
	}
	pairToken = ticket.Token

	posText := "Slot *#1* — generating QR right now!"
	if ticket.Position > 0 {
		posText = fmt.Sprintf("Slot *#%d in queue* — QR will be generated automatically once the previous buyer finishes.", ticket.Position+1)
	}
	webLine := ""
	if ai.IsWebServerRunning() {
		webLine = fmt.Sprintf("\n• *Buyer Pairing Page:* %s/pair/%s", publicBaseURL(), ticket.Token)
	}
	utils.SendReply(client, chatJID, fmt.Sprintf(
		"🎟️ *Sequential QR Pairing Queued*\n• *Label:* %s\n• *Status:* %s%s\n• *Ticket:* `%s`",
		ticket.Label, posText, webLine, ticket.Token[:8],
	))
}

func cmdTrackBot(client *whatsmeow.Client, msg *events.Message, args []string) {
	store := db.GetBotStore()
	q := pairing.DefaultQueue()

	var b strings.Builder
	b.WriteString("🤖 *Bot Tenants & Sequential QR Queue*\n\n")
	if store != nil {
		tenants, _ := store.ListTenants()
		fmt.Fprintf(&b, "*Active Tenants (%d):*\n", len(tenants))
		if len(tenants) == 0 {
			b.WriteString("• _(none registered yet)_\n")
		}
		for _, t := range tenants {
			exp := "Unlimited"
			if t.ExpiresAt > 0 {
				rem := time.Until(time.Unix(t.ExpiresAt, 0)).Round(time.Hour)
				if rem <= 0 {
					exp = "EXPIRED"
				} else {
					exp = fmt.Sprintf("%dd %dh left", int(rem.Hours())/24, int(rem.Hours())%24)
				}
			}
			fmt.Fprintf(&b, "• `%s` (%s) | Owner: `%s` | %s\n", t.AccountID, t.BotName, t.OwnerJID, exp)
		}
	}
	if q != nil {
		tickets := q.List()
		active := 0
		for _, t := range tickets {
			if t.Status == pairing.StatusQueued || t.Status == pairing.StatusPairing {
				active++
			}
		}
		fmt.Fprintf(&b, "\n*Sequential QR Queue (%d waiting/active):*\n", active)
		for _, t := range tickets {
			if t.Status == pairing.StatusQueued || t.Status == pairing.StatusPairing {
				fmt.Fprintf(&b, "• #%d `%s` — %s (%s)\n", t.Position+1, t.Token[:8], t.Label, t.Status)
			}
		}
	}
	utils.SendReply(client, msg.Info.Chat, strings.TrimSpace(b.String()))
}

func cmdBotInfo(client *whatsmeow.Client, msg *events.Message, args []string) {
	conf, _ := config.LoadConfig()
	botName := "NopeBot"
	if conf != nil && conf.Settings.BotName != "" {
		botName = conf.Settings.BotName
	}
	_, tenant := tenantForClient(client)
	if tenant != nil && tenant.BotName != "" {
		botName = tenant.BotName
	}
	uptime := time.Since(handlers.BotStartTime()).Round(time.Second)
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	webStatus := "OFF (`.web on` to enable)"
	if ai.IsWebServerRunning() {
		webStatus = publicBaseURL()
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"╭─〔 *%s* 〕\n│ • *Platform:* Android Companion (View-Once Ready)\n│ • *Runtime:* %s\n│ • *Commands:* %d\n│ • *Memory:* %.1f MB\n│ • *Goroutines:* %d\n│ • *SQLite:* Sequential WAL\n│ • *Web UI:* %s\n╰──────────",
		botName, uptime, len(handlers.PrimaryCommands), float64(m.Alloc)/1024/1024, runtime.NumGoroutine(), webStatus,
	))
}

func cmdBotSettings(client *whatsmeow.Client, msg *events.Message, args []string) {
	_, t := tenantForClient(client)
	if t == nil {
		utils.SendReply(client, msg.Info.Chat, "⚠️ BotStore not initialized.")
		return
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"⚙️ *Bot Settings (`%s`)*\n• Name: *%s*\n• Owner: `%s`\n• Custom Prefix: `%s`\n• SelfMode: `%v`\n• GroupMode: `%v`\n• AutoRead: `%v`\n• RejectCall: `%v`\n• AnswerCall: `%s`\n• NSFW: `%v`\n• Pacing: `%dms`",
		t.AccountID, t.BotName, t.OwnerJID, t.Prefix, t.SelfMode, t.GroupMode, t.AutoRead, t.RejectCall, t.AnswerCall, t.NSFWEnabled, t.PacingMS,
	))
}

func cmdToggleTenantBool(field string) func(*whatsmeow.Client, *events.Message, []string) {
	return func(client *whatsmeow.Client, msg *events.Message, args []string) {
		store, t := tenantForClient(client)
		if store == nil || t == nil {
			utils.SendReply(client, msg.Info.Chat, "⚠️ BotStore unavailable.")
			return
		}
		arg := ""
		if len(args) > 0 {
			arg = strings.ToLower(strings.TrimSpace(args[0]))
		}
		apply := func(cur bool) bool {
			switch arg {
			case "on", "true", "1", "enable":
				return true
			case "off", "false", "0", "disable":
				return false
			default:
				return !cur
			}
		}
		var state bool
		switch field {
		case "self":
			t.SelfMode = apply(t.SelfMode)
			state = t.SelfMode
		case "group":
			t.GroupMode = apply(t.GroupMode)
			state = t.GroupMode
		case "autoread":
			t.AutoRead = apply(t.AutoRead)
			state = t.AutoRead
		case "rejectcall":
			t.RejectCall = apply(t.RejectCall)
			state = t.RejectCall
		}
		_ = store.SaveTenant(t)
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ `%s` is now *%v*.", field, state))
	}
}

func cmdAnswerCall(client *whatsmeow.Client, msg *events.Message, args []string) {
	store, t := tenantForClient(client)
	if store == nil || t == nil {
		return
	}
	val := strings.TrimSpace(strings.Join(args, " "))
	if val == "" || strings.EqualFold(val, "off") {
		t.AnswerCall = ""
		_ = store.SaveTenant(t)
		utils.SendReply(client, msg.Info.Chat, "✅ Call auto-reply cleared.")
		return
	}
	t.AnswerCall = val
	t.RejectCall = true
	_ = store.SaveTenant(t)
	utils.SendReply(client, msg.Info.Chat, "✅ RejectCall enabled with auto-reply: "+val)
}

func cmdPacing(client *whatsmeow.Client, msg *events.Message, args []string) {
	store, t := tenantForClient(client)
	if store == nil || t == nil {
		return
	}
	if len(args) == 0 {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⏱️ Current command pacing: `%dms`. Usage: `.pacing <ms>` (0 to disable).", t.PacingMS))
		return
	}
	ms, err := strconv.Atoi(strings.TrimSpace(args[0]))
	if err != nil || ms < 0 || ms > 60000 {
		utils.SendReply(client, msg.Info.Chat, "⚠️ Provide a value between 0 and 60000 ms.")
		return
	}
	t.PacingMS = ms
	_ = store.SaveTenant(t)
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Command pacing set to `%dms`.", ms))
}

func cmdNSFW(client *whatsmeow.Client, msg *events.Message, args []string) {
	store := db.GetBotStore()
	if store == nil {
		return
	}
	conf, _ := config.LoadConfig()
	isOwner := handlers.IsBotOrTenantOwner(client, msg, conf)
	arg := ""
	if len(args) > 0 {
		arg = strings.ToLower(strings.TrimSpace(args[0]))
	}
	toggle := func(cur bool) bool {
		if arg == "on" || arg == "1" || arg == "enable" {
			return true
		}
		if arg == "off" || arg == "0" || arg == "disable" {
			return false
		}
		return !cur
	}
	if msg.Info.IsGroup {
		isAdmin, _ := handlers.IsMessageGroupAdmin(client, msg)
		if !isAdmin && !isOwner {
			utils.SendReply(client, msg.Info.Chat, "🛡️ Group Admin required to toggle NSFW.")
			return
		}
		gcfg, _ := store.GetGroupConfig(msg.Info.Chat.ToNonAD().String())
		gcfg.NSFWEnabled = toggle(gcfg.NSFWEnabled)
		_ = store.SaveGroupConfig(gcfg)
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🔞 Group NSFW is now *%v*.", gcfg.NSFWEnabled))
		return
	}
	if !isOwner {
		utils.SendReply(client, msg.Info.Chat, "⛔ Owner required to toggle bot NSFW.")
		return
	}
	_, t := tenantForClient(client)
	if t != nil {
		t.NSFWEnabled = toggle(t.NSFWEnabled)
		_ = store.SaveTenant(t)
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🔞 Bot NSFW is now *%v*.", t.NSFWEnabled))
	}
}

func cmdSetBotName(client *whatsmeow.Client, msg *events.Message, args []string) {
	store, t := tenantForClient(client)
	name := strings.TrimSpace(strings.Join(args, " "))
	if name == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.setbotname <new name>`")
		return
	}
	if store != nil && t != nil {
		t.BotName = name
		_ = store.SaveTenant(t)
	}
	if conf, err := config.LoadConfig(); err == nil && conf != nil {
		conf.Settings.BotName = name
		_ = config.SaveConfig(conf)
	}
	utils.SendReply(client, msg.Info.Chat, "✅ Bot name updated to *"+name+"*.")
}

func cmdSetBotOwner(client *whatsmeow.Client, msg *events.Message, args []string) {
	store, t := tenantForClient(client)
	phone := utils.NormalizeTarget(strings.Join(args, " "))
	if phone == "" || phone == "all" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.setbotowner <phone>` (e.g. `.setbotowner 628123456789`)")
		return
	}
	if store != nil && t != nil {
		t.OwnerJID = phone
		_ = store.SaveTenant(t)
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Tenant owner set to `%s`.", phone))
}

func cmdSetPP(client *whatsmeow.Client, msg *events.Message, args []string) {
	target := utils.ExtractQuotedOrOwnMessage(msg)
	if target == nil || target.GetImageMessage() == nil {
		utils.SendReply(client, msg.Info.Chat, "📷 Reply to an image with `.setpp` to update the bot profile picture.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, _, _, err := utils.DownloadMedia(ctx, client, target)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Failed to download image: "+err.Error())
		return
	}
	if _, err := client.SetGroupPhoto(ctx, waTypes.EmptyJID, data); err != nil {
		utils.SendReply(client, msg.Info.Chat, "⚠️ Could not update profile picture directly: "+err.Error())
		return
	}
	utils.SendReply(client, msg.Info.Chat, "✅ Profile picture updated.")
}

func cmdGetPrivacy(client *whatsmeow.Client, msg *events.Message, args []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ps, err := client.TryFetchPrivacySettings(ctx, true)
	if err != nil || ps == nil {
		fallback := client.GetPrivacySettings(ctx)
		ps = &fallback
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"🔐 *WhatsApp Privacy Settings*\n• Group Add: `%s`\n• Last Seen: `%s`\n• Status: `%s`\n• Profile Photo: `%s`\n• Read Receipts: `%s`\n• Online: `%s`\n• Call Add: `%s`",
		ps.GroupAdd, ps.LastSeen, ps.Status, ps.Profile, ps.ReadReceipts, ps.Online, ps.CallAdd,
	))
}

func cmdSetPrivacy(client *whatsmeow.Client, msg *events.Message, args []string) {
	fields := strings.Fields(strings.Join(args, " "))
	if len(fields) < 2 {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.setprivacy <groupadd|last|status|profile|readreceipts|online> <all|contacts|none|match_last_seen>`")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.SetPrivacySetting(ctx, waTypes.PrivacySettingType(strings.ToLower(fields[0])), waTypes.PrivacySetting(strings.ToLower(fields[1])))
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Failed to update privacy: "+err.Error())
		return
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Privacy `%s` updated to `%s`.", fields[0], fields[1]))
}

func cmdStatusPost(client *whatsmeow.Client, msg *events.Message, args []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	caption := strings.TrimSpace(strings.Join(args, " "))

	quoted := utils.ExtractQuotedOrOwnMessage(msg)
	if quoted != nil && (quoted.GetImageMessage() != nil || quoted.GetVideoMessage() != nil) {
		data, _, _, err := utils.DownloadMedia(ctx, client, quoted)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Failed to download media: "+err.Error())
			return
		}
		mimeType := utils.MediaMIME(quoted, data)
		var statusMsg *waE2E.Message
		if quoted.GetImageMessage() != nil {
			up, upErr := client.Upload(ctx, data, whatsmeow.MediaImage)
			if upErr != nil {
				utils.SendReply(client, msg.Info.Chat, "❌ Status upload failed: "+upErr.Error())
				return
			}
			if !strings.HasPrefix(mimeType, "image/") {
				mimeType = "image/jpeg"
			}
			statusMsg = &waE2E.Message{
				ImageMessage: &waE2E.ImageMessage{
					URL:           proto.String(up.URL),
					DirectPath:    proto.String(up.DirectPath),
					MediaKey:      up.MediaKey,
					Mimetype:      proto.String(mimeType),
					FileSHA256:    up.FileSHA256,
					FileEncSHA256: up.FileEncSHA256,
					FileLength:    proto.Uint64(up.FileLength),
					Caption:       proto.String(caption),
				},
			}
		} else {
			up, upErr := client.Upload(ctx, data, whatsmeow.MediaVideo)
			if upErr != nil {
				utils.SendReply(client, msg.Info.Chat, "❌ Status upload failed: "+upErr.Error())
				return
			}
			statusMsg = &waE2E.Message{
				VideoMessage: &waE2E.VideoMessage{
					URL:           proto.String(up.URL),
					DirectPath:    proto.String(up.DirectPath),
					MediaKey:      up.MediaKey,
					Mimetype:      proto.String("video/mp4"),
					FileSHA256:    up.FileSHA256,
					FileEncSHA256: up.FileEncSHA256,
					FileLength:    proto.Uint64(up.FileLength),
					Caption:       proto.String(caption),
					Seconds:       quoted.GetVideoMessage().Seconds,
					JPEGThumbnail: quoted.GetVideoMessage().JPEGThumbnail,
				},
			}
		}
		resp, err := utils.SendStatusBroadcast(ctx, client, statusMsg)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Status post failed: "+err.Error())
			return
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Media posted to WhatsApp Status (reshareable)!\n*ID:* `%s`", resp.ID))
		return
	}

	if caption == "" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.statuspost <text>` or reply to an image/video.")
		return
	}
	resp, err := utils.SendStatusBroadcast(ctx, client, &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:           proto.String(caption),
			BackgroundArgb: proto.Uint32(0xFF005C4B),
		},
	})
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Status post failed: "+err.Error())
		return
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Text posted to WhatsApp Status (reshareable)!\n*ID:* `%s`", resp.ID))
}

func cmdChannelPost(client *whatsmeow.Client, msg *events.Message, args []string) {
	fields := strings.SplitN(strings.TrimSpace(strings.Join(args, " ")), " ", 2)
	if len(fields) < 2 {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.channelpost <channel_jid@newsletter> <message>`")
		return
	}
	chJID, err := waTypes.ParseJID(fields[0])
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Invalid channel JID.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := client.SendMessage(ctx, chJID, &waE2E.Message{Conversation: proto.String(fields[1])}); err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Channel post failed: "+err.Error())
		return
	}
	utils.SendReply(client, msg.Info.Chat, "✅ Posted to channel.")
}

func cmdListGroup(client *whatsmeow.Client, msg *events.Message, args []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	groups, err := client.GetJoinedGroups(ctx)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, "❌ Failed to fetch groups: "+err.Error())
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "👥 *Joined Groups (%d)*\n\n", len(groups))
	for i, g := range groups {
		fmt.Fprintf(&b, "%d. *%s* (%d members)\n   `%s`\n", i+1, g.Name, len(g.Participants), g.JID.String())
		if i >= 49 {
			fmt.Fprintf(&b, "\n...and %d more groups.", len(groups)-50)
			break
		}
	}
	utils.SendReply(client, msg.Info.Chat, strings.TrimSpace(b.String()))
}

func cmdClearChat(client *whatsmeow.Client, msg *events.Message, args []string) {
	utils.SendReply(client, msg.Info.Chat, "🧹 Local chat session state cleared for this conversation.")
}

func cmdGoStats(client *whatsmeow.Client, msg *events.Message, args []string) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"🐹 *Go Runtime Stats*\n• Go Version: `%s`\n• OS/Arch: `%s/%s`\n• CPUs: `%d`\n• Goroutines: `%d`\n• Heap Alloc: `%.2f MB`\n• Heap Sys: `%.2f MB`\n• Total Alloc: `%.2f MB`\n• GC Cycles: `%d`",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.NumGoroutine(),
		float64(m.Alloc)/1024/1024, float64(m.Sys)/1024/1024, float64(m.TotalAlloc)/1024/1024, m.NumGC,
	))
}

func cmdMsgStats(client *whatsmeow.Client, msg *events.Message, args []string) {
	store := db.GetBotStore()
	totalStored := int64(0)
	walMode := "wal"
	if store != nil {
		totalStored = store.TotalMessageCount()
		if jm := store.Status()["journal_mode"]; jm != "" {
			walMode = jm
		}
	}
	utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
		"📊 *Bot Telemetry*\n• Uptime: `%s`\n• Messages (session): `%d`\n• Commands (session): `%d`\n• Tracked Messages (DB): `%d`\n• Registered Commands: `%d`\n• SQLite Mode: `%s`",
		time.Since(handlers.BotStartTime()).Round(time.Second),
		handlers.TotalMessagesHandled.Load(),
		handlers.TotalCommandsHandled.Load(),
		totalStored,
		len(handlers.PrimaryCommands),
		strings.ToUpper(walMode),
	))
}

func cmdWebServer(client *whatsmeow.Client, msg *events.Message, args []string) {
	action := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	switch action {
	case "", "status":
		if ai.IsWebServerRunning() {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🌐 Website is currently *ON*.\n• URL: %s\n• Arcade: %s/games\n\nUse `.web off` to turn it off.", publicBaseURL(), publicBaseURL()))
		} else {
			utils.SendReply(client, msg.Info.Chat, "🔒 Website is currently *OFF*.\n\nUse `.web on` to turn it on.")
		}
	case "on", "start", "1", "true":
		if ai.IsWebServerRunning() {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🌐 Website is already *ON* (%s).", publicBaseURL()))
			return
		}
		if err := ai.StartWebServer(); err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Failed to start website: "+err.Error())
			return
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Website turned *ON*.\n• URL: %s\n• Arcade: %s/games", publicBaseURL(), publicBaseURL()))
	case "off", "stop", "0", "false":
		if !ai.IsWebServerRunning() {
			utils.SendReply(client, msg.Info.Chat, "🔒 Website is already *OFF*.")
			return
		}
		if err := ai.StopWebServer(); err != nil {
			utils.SendReply(client, msg.Info.Chat, "⚠️ Website stopped with warning: "+err.Error())
			return
		}
		utils.SendReply(client, msg.Info.Chat, "🔒 Website turned *OFF*.")
	case "toggle":
		if ai.IsWebServerRunning() {
			if err := ai.StopWebServer(); err != nil {
				utils.SendReply(client, msg.Info.Chat, "⚠️ Website stopped with warning: "+err.Error())
				return
			}
			utils.SendReply(client, msg.Info.Chat, "🔒 Website turned *OFF*.")
		} else {
			if err := ai.StartWebServer(); err != nil {
				utils.SendReply(client, msg.Info.Chat, "❌ Failed to start website: "+err.Error())
				return
			}
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Website turned *ON*.\n• URL: %s\n• Arcade: %s/games", publicBaseURL(), publicBaseURL()))
		}
	default:
		utils.SendReply(client, msg.Info.Chat, "Usage: `.web [on|off|toggle|status]`")
	}
}

func formatStorageReport(u db.StorageUsage, policy db.StoragePolicy) string {
	return fmt.Sprintf(
		"💾 *Bot Storage Usage*\n"+
			"• `db/webmedia`: `%s` (%d files, cap `%s`)\n"+
			"• `db/webchat.db`: `%s` (cap `%d` msgs)\n"+
			"• `db/session.db`: `%s`\n"+
			"• `db/botdata.db`: `%s`\n"+
			"• `db/conversations`: `%s`\n"+
			"• `bin_cache`: `%s`\n"+
			"• `temp`: `%s`\n"+
			"• `workspace`: `%s`\n"+
			"• *Total:* `%s`\n\n"+
			"Commands: `.storage clean` (prune old cache/DB) • `.storage purge` (wipe all cached web media)",
		db.FormatBytes(u.WebMediaBytes), u.WebMediaFiles, db.FormatBytes(policy.MaxMediaBytes),
		db.FormatBytes(u.WebChatDBBytes), policy.MaxMessages,
		db.FormatBytes(u.SessionDBBytes),
		db.FormatBytes(u.BotDataDBBytes),
		db.FormatBytes(u.ConversationsBytes),
		db.FormatBytes(u.BinCacheBytes),
		db.FormatBytes(u.TempBytes),
		db.FormatBytes(u.WorkspaceBytes),
		db.FormatBytes(u.TotalBytes),
	)
}

func cmdStorage(client *whatsmeow.Client, msg *events.Message, args []string) {
	action := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	policy := db.DefaultStoragePolicyFromEnv()

	switch action {
	case "", "status", "info":
		u := db.MeasureStorage("db")
		utils.SendReply(client, msg.Info.Chat, formatStorageReport(u, policy))

	case "clean", "prune":
		var res db.StoragePruneResult
		if cs := db.GetDefaultChatStore(); cs != nil {
			res = cs.PruneStorage(policy)
		}
		tmpFiles, tmpBytes := db.SweepStaleTempFiles(1 * time.Hour)
		if bs := db.GetBotStore(); bs != nil {
			bs.Checkpoint()
		}
		u := db.MeasureStorage("db")
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
			"🧹 *Storage Cleanup Complete*\n"+
				"• Media files pruned: `%d` (`%s`)\n"+
				"• Old messages pruned: `%d`\n"+
				"• Stale media refs cleared: `%d`\n"+
				"• Temp items removed: `%d` (`%s`)\n\n%s",
			res.FilesRemoved, db.FormatBytes(res.BytesFreed),
			res.MessagesDeleted,
			res.MediaProtosCleared,
			tmpFiles, db.FormatBytes(tmpBytes),
			formatStorageReport(u, policy),
		))

	case "purge", "media", "clear":
		var res db.StoragePruneResult
		if cs := db.GetDefaultChatStore(); cs != nil {
			res = cs.PurgeWebMedia()
		}
		tmpFiles, tmpBytes := db.SweepStaleTempFiles(0)
		if bs := db.GetBotStore(); bs != nil {
			bs.Checkpoint()
		}
		u := db.MeasureStorage("db")
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf(
			"🗑️ *Web Media Cache Purged*\n"+
				"• Media files removed: `%d` (`%s`)\n"+
				"• DB media refs cleared & vacuumed: `%d`\n"+
				"• Temp items removed: `%d` (`%s`)\n\n%s",
			res.FilesRemoved, db.FormatBytes(res.BytesFreed),
			res.MediaProtosCleared,
			tmpFiles, db.FormatBytes(tmpBytes),
			formatStorageReport(u, policy),
		))

	default:
		utils.SendReply(client, msg.Info.Chat, "Usage: `.storage [status|clean|purge]`")
	}
}

func cmdTestButtons(client *whatsmeow.Client, msg *events.Message, args []string) {
	mode := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if mode == "" {
		mode = "native"
	}

	// Avoid mixing bare text-only cta_copy in 1:1 chats because consumer Android
	// silently drops text-only cta_copy InteractiveMessages from non-enterprise senders.
	nativeButtons := []utils.InteractiveButton{
		{Name: "quick_reply", DisplayText: "🏓 Ping", ID: ".ping"},
		{Name: "quick_reply", DisplayText: "🧠 RAM", ID: ".ram"},
		{Name: "cta_url", DisplayText: "🌐 Open GitHub", URL: "https://github.com/okihann/whatbot"},
	}
	legacyButtons := []utils.QuickReply{
		{ID: ".ping", Text: "🏓 Ping"},
		{ID: ".ram", Text: "🧠 RAM"},
		{ID: ".storage", Text: "💾 Storage"},
	}

	sendVariant := func(variant string) (string, error) {
		switch variant {
		case "native":
			resp, err := utils.SendInteractiveButtons(
				client, msg.Info.Chat,
				"🧪 Interactive Button Test (native)",
				"Tap a button below to test NativeFlow rendering (quick_reply + cta_url, mixed v=9).",
				"Experimental • whatsmeow AdditionalNodes",
				nativeButtons,
				utils.InteractiveOptions{},
			)
			return resp.ID, err
		case "viewonce", "vo":
			resp, err := utils.SendInteractiveButtons(
				client, msg.Info.Chat,
				"🧪 Interactive Button Test (viewonce)",
				"Tap a button below to test ViewOnce-wrapped NativeFlow rendering (MessageVersion=3).",
				"Experimental • ViewOnce wrapper",
				nativeButtons,
				utils.InteractiveOptions{WrapViewOnce: true, MessageVersion: 3},
			)
			return resp.ID, err
		case "v2", "buttons":
			resp, err := utils.SendButtonsV2(
				client, msg.Info.Chat,
				"🧪 ButtonV2 Test",
				"Location Header + NativeFlow mixed v=9",
				"Tap a button below to test ButtonV2 rendering.",
				"Experimental • ButtonV2",
				legacyButtons,
			)
			return resp.ID, err
		case "offer", "copy":
			resp, err := utils.SendOfferCopyButton(
				client, msg.Info.Chat,
				"🧪 Copy-Code Offer Card",
				"Tap below to test limited_time_offer copy-code rendering on Android/iOS.",
				"Experimental • limited_time_offer",
				"NopeBot Test Code",
				"NOPEBOT-TEST",
				"https://github.com/okihann/whatbot",
			)
			return resp.ID, err
		case "bizbot":
			resp, err := utils.SendInteractiveButtons(
				client, msg.Info.Chat,
				"🧪 Interactive Button Test (bizbot)",
				"Tap a button below to test NativeFlow + <bot biz_bot=\"1\"/>.",
				"Experimental • biz_bot workaround",
				nativeButtons,
				utils.InteractiveOptions{IncludeBizBotNode: true},
			)
			return resp.ID, err
		case "legacy":
			resp, err := utils.SendButtons(
				client, msg.Info.Chat,
				"🧪 Legacy ButtonsMessage Test",
				"Tap a button below to test legacy ButtonsMessage rendering.",
				"Legacy ButtonsMessage",
				legacyButtons,
			)
			return resp.ID, err
		default:
			return "", fmt.Errorf("unknown mode %q", variant)
		}
	}

	if mode == "all" {
		var results []string
		for _, v := range []string{"native", "viewonce", "v2", "offer", "bizbot", "legacy"} {
			if id, err := sendVariant(v); err != nil {
				results = append(results, fmt.Sprintf("• `%s`: ❌ %v", v, err))
			} else {
				results = append(results, fmt.Sprintf("• `%s`: ✅ sent (`%s`)", v, id))
			}
		}
		utils.SendReply(client, msg.Info.Chat, "🧪 *Button Test Results*\n"+strings.Join(results, "\n")+"\n\nCheck which variant(s) render on Android, iOS, and Web.")
		return
	}

	valid := map[string]bool{"native": true, "viewonce": true, "vo": true, "v2": true, "buttons": true, "offer": true, "copy": true, "bizbot": true, "legacy": true}
	if !valid[mode] {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.testbtn [native|viewonce|v2|offer|bizbot|legacy|all]`")
		return
	}

	if id, err := sendVariant(mode); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to send `%s` button test: %v", mode, err))
	} else {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Sent `%s` button test (`%s`). If no card appeared above, try `.testbtn all`.", mode, id))
	}
}

func buildLiveRichMenuData(client *whatsmeow.Client, msg *events.Message) utils.RichMenuData {
	conf, _ := config.LoadConfig()
	prefix := "."
	botName := "NopeBot"
	if conf != nil {
		if conf.Settings.Prefix != "" {
			prefix = conf.Settings.Prefix
		}
		if conf.Settings.BotName != "" {
			botName = conf.Settings.BotName
		}
	}
	lang := i18n.ResolveLang(client, msg)

	byCat := make(map[string][]utils.RichMenuCommand)
	total := 0
	for _, cmd := range handlers.PrimaryCommands {
		if !handlers.IsCommandAvailable(cmd) {
			continue
		}
		cat := i18n.NormalizeCategory(cmd.Category)
		byCat[cat] = append(byCat[cat], utils.RichMenuCommand{
			Name: cmd.Name,
			Desc: i18n.CommandDescription(lang, cmd.Name, cmd.Description),
		})
		total++
	}

	cats := make([]utils.RichMenuCategory, 0, len(i18n.CanonicalCategoryList))
	for _, meta := range i18n.CanonicalCategoryList {
		cmds := byCat[meta.Key]
		if len(cmds) == 0 {
			continue
		}
		sort.Slice(cmds, func(i, j int) bool { return cmds[i].Name < cmds[j].Name })
		title := meta.TitleEN
		if strings.EqualFold(lang, i18n.LangID) && meta.TitleID != "" {
			title = meta.TitleID
		}
		cats = append(cats, utils.RichMenuCategory{
			Key:      meta.Key,
			Title:    title,
			Emoji:    meta.Emoji,
			Commands: cmds,
		})
	}

	webState := "Web OFF"
	if ai.IsWebServerRunning() {
		webState = "Web ON"
	}

	return utils.RichMenuData{
		BotName:    botName,
		Subtitle:   fmt.Sprintf("%s • %s", i18n.T(lang, "menu.assistant", botName, total), webState),
		Prefix:     prefix,
		Footer:     fmt.Sprintf("Use %smenu text for classic text menu", prefix),
		PrevLabel:  i18n.T(lang, "menu.prev"),
		NextLabel:  i18n.T(lang, "menu.next"),
		CmdsUnit:   i18n.T(lang, "menu.cmds_unit"),
		TotalCmds:  total,
		Categories: cats,
	}
}

func cmdTestMenu(client *whatsmeow.Client, msg *events.Message, args []string) {
	mode := "html"
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		mode = strings.ToLower(strings.TrimSpace(args[0]))
	}

	menu := buildLiveRichMenuData(client, msg)
	if len(menu.Categories) == 0 {
		utils.SendReply(client, msg.Info.Chat, "⚠️ No available commands to render.")
		return
	}

	sendVariant := func(variant string) (string, error) {
		switch variant {
		case "html":
			resp, err := utils.SendRichHTMLMenu(client, msg.Info.Chat, menu)
			return resp.ID, err
		case "html2", "genai":
			resp, err := utils.SendRichHTML2Menu(client, msg.Info.Chat, menu)
			return resp.ID, err
		case "table":
			resp, err := utils.SendRichTableMenu(client, msg.Info.Chat, menu)
			return resp.ID, err
		case "a2ui":
			resp, err := utils.SendA2UIMenu(client, msg.Info.Chat, menu)
			return resp.ID, err
		default:
			return "", fmt.Errorf("unknown mode %q", variant)
		}
	}

	if mode == "all" {
		var results []string
		for _, v := range []string{"html", "html2", "table", "a2ui"} {
			if id, err := sendVariant(v); err != nil {
				results = append(results, fmt.Sprintf("• `%s`: ❌ %v", v, err))
			} else {
				results = append(results, fmt.Sprintf("• `%s`: ✅ sent + rich-fix (`%s`)", v, id))
			}
		}
		utils.SendReply(client, msg.Info.Chat, "🧪 *Rich Menu Test Results*\n"+strings.Join(results, "\n")+"\n\nCheck which variant(s) render on Android, iOS, and Web.")
		return
	}

	if mode != "html" && mode != "html2" && mode != "genai" && mode != "table" && mode != "a2ui" {
		utils.SendReply(client, msg.Info.Chat, "Usage: `.testmenu [html|html2|table|a2ui|all]`")
		return
	}

	if id, err := sendVariant(mode); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Failed to send `%s` menu test: %v", mode, err))
	} else {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Sent `%s` rich menu + rich-fix (`%s`). Try `.testmenu all` to compare all formats.", mode, id))
	}
}

func cmdRAM(client *whatsmeow.Client, msg *events.Message, args []string) {
	arg := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	rawText := strings.ToLower(strings.TrimSpace(utils.GetTextFromMessage(msg.Message)))
	firstWord := ""
	if fields := strings.Fields(rawText); len(fields) > 0 {
		firstWord = strings.TrimLeft(fields[0], "./!")
	}

	doClean := arg == "clean" || arg == "free" || arg == "gc" || arg == "now" ||
		(arg == "" && (firstWord == "freeram" || firstWord == "gc" || firstWord == "memclean"))

	if doClean {
		res := utils.RunRAMCleanup(true)
		var b strings.Builder
		b.WriteString("🧹 *RAM Cleanup Complete*\n")
		if res.Before.RSSBytes > 0 || res.After.RSSBytes > 0 {
			fmt.Fprintf(&b, "• OS RSS: `%.1f MB` → `%.1f MB`\n",
				float64(res.Before.RSSBytes)/(1024*1024),
				float64(res.After.RSSBytes)/(1024*1024))
		}
		fmt.Fprintf(&b, "• Heap In-Use: `%.1f MB` → `%.1f MB`\n",
			float64(res.Before.HeapInuse)/(1024*1024),
			float64(res.After.HeapInuse)/(1024*1024))
		fmt.Fprintf(&b, "• Heap Alloc: `%.1f MB` → `%.1f MB`\n",
			float64(res.Before.HeapAlloc)/(1024*1024),
			float64(res.After.HeapAlloc)/(1024*1024))
		if res.MsgMediaFreed > 0 {
			fmt.Fprintf(&b, "• MsgCache Media Trimmed: `%.1f MB`\n", float64(res.MsgMediaFreed)/(1024*1024))
		}
		fmt.Fprintf(&b, "• Time: `%s`\n\n%s", res.DurationElapsed.Round(time.Millisecond), utils.FormatRAMSummary(res.After))
		utils.SendReply(client, msg.Info.Chat, b.String())
		return
	}

	snap := utils.ReadMemorySnapshot()
	utils.SendReply(client, msg.Info.Chat, utils.FormatRAMSummary(snap)+"\n\n_Run `.ram clean` or `.freeram` to free memory immediately._")
}

var (
	testStickerMu   sync.RWMutex
	testStickerWebP []byte
	testStickerAnim bool
)

func cmdTestStickerReact(client *whatsmeow.Client, msg *events.Message, args []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	arg := strings.TrimSpace(strings.Join(args, " "))
	ctxInfo := utils.ExtractContextInfo(msg.Message)

	// Determine parent message key to attach the sticker reaction to.
	targetID := msg.Info.ID
	targetFromMe := msg.Info.IsFromMe
	targetParticipant := ""
	if msg.Info.IsGroup && !targetFromMe {
		targetParticipant = msg.Info.Sender.ToNonAD().String()
	}

	var quoted *waE2E.Message
	if ctxInfo != nil && ctxInfo.GetStanzaID() != "" {
		targetID = ctxInfo.GetStanzaID()
		quoted = utils.UnwrapMessage(ctxInfo.GetQuotedMessage())
		p := strings.TrimSpace(ctxInfo.GetParticipant())
		ownPN := ""
		ownLID := ""
		if client.Store != nil {
			if client.Store.ID != nil {
				ownPN = client.Store.ID.ToNonAD().User
			}
			if client.Store.LID.User != "" {
				ownLID = client.Store.LID.ToNonAD().User
			}
		}
		if p != "" {
			pj, _ := waTypes.ParseJID(p)
			pUser := pj.ToNonAD().User
			targetFromMe = (ownPN != "" && pUser == ownPN) || (ownLID != "" && pUser == ownLID)
			if msg.Info.IsGroup && !targetFromMe {
				targetParticipant = pj.ToNonAD().String()
			} else {
				targetParticipant = ""
			}
		} else {
			targetFromMe = false
			targetParticipant = ""
		}
	}

	// Determine WebP sticker bytes:
	// 1. Replied sticker -> download & cache it.
	// 2. Replied image -> convert to WebP & cache it.
	// 3. Explicit text label (e.g. `.testsreact GG`) -> render badge sticker.
	// 4. Cached sticker if previously set, else default "OK!" badge sticker.
	var webpData []byte
	isAnim := false
	saveOnly := strings.EqualFold(arg, "set") || strings.EqualFold(arg, "save")

	if quoted != nil && quoted.GetStickerMessage() != nil {
		data, err := client.Download(ctx, quoted.GetStickerMessage())
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Failed to download replied sticker: "+err.Error())
			return
		}
		webpData = data
		isAnim = quoted.GetStickerMessage().GetIsAnimated()
		testStickerMu.Lock()
		testStickerWebP = webpData
		testStickerAnim = isAnim
		testStickerMu.Unlock()
	} else if quoted != nil && quoted.GetImageMessage() != nil {
		data, err := client.Download(ctx, quoted.GetImageMessage())
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Failed to download replied image: "+err.Error())
			return
		}
		converted, err := utils.ConvertImageToWebP(data, true, "NopeBot React", "NopeBot")
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Failed to convert image to WebP sticker: "+err.Error())
			return
		}
		webpData = converted
		testStickerMu.Lock()
		testStickerWebP = webpData
		testStickerAnim = false
		testStickerMu.Unlock()
	} else if arg != "" && !saveOnly {
		rendered, err := utils.RenderBadgeStickerWebP(arg)
		if err != nil {
			utils.SendReply(client, msg.Info.Chat, "❌ Failed to render test sticker: "+err.Error())
			return
		}
		webpData = rendered
	} else {
		testStickerMu.RLock()
		webpData = testStickerWebP
		isAnim = testStickerAnim
		testStickerMu.RUnlock()
		if len(webpData) == 0 {
			rendered, err := utils.RenderBadgeStickerWebP("OK!")
			if err != nil {
				utils.SendReply(client, msg.Info.Chat, "❌ Failed to render default test sticker: "+err.Error())
				return
			}
			webpData = rendered
		}
	}

	parentKey := &waCommon.MessageKey{
		RemoteJID: proto.String(msg.Info.Chat.ToNonAD().String()),
		FromMe:    proto.Bool(targetFromMe),
		ID:        proto.String(targetID),
	}
	if targetParticipant != "" {
		parentKey.Participant = proto.String(targetParticipant)
	}

	if _, err := utils.SendStickerReaction(ctx, client, msg.Info.Chat, parentKey, webpData, isAnim); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Sticker reaction failed: %v", err))
		return
	}
	if saveOnly {
		utils.SendReply(client, msg.Info.Chat, "✅ Sticker saved as default reaction & attached! Now reply to any message with `.testsreact`.")
	}
}

func parseTesperArgs(raw string, defaultChat waTypes.JID, inGroup bool) (targetGroup waTypes.JID, template string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.Index(trimmed, "|"); idx >= 0 {
		left := strings.TrimSpace(trimmed[:idx])
		right := strings.TrimSpace(trimmed[idx+1:])
		if gid, valid := utils.NormalizeGroupJID(left, !inGroup); valid {
			if right == "" {
				right = "Halo @user 🌀"
			}
			return gid, right, true
		}
	}
	if trimmed != "" {
		fields := strings.SplitN(trimmed, " ", 2)
		if gid, valid := utils.NormalizeGroupJID(fields[0], !inGroup); valid {
			tmpl := "Halo @user 🌀"
			if len(fields) == 2 && strings.TrimSpace(fields[1]) != "" {
				tmpl = strings.TrimSpace(fields[1])
			}
			return gid, tmpl, true
		}
	}
	if inGroup {
		if trimmed == "" {
			trimmed = "Halo @user 🌀"
		}
		return defaultChat.ToNonAD(), trimmed, true
	}
	return waTypes.EmptyJID, "", false
}

func cmdTestPerViewerMention(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	targetGroup, template, ok := parseTesperArgs(raw, msg.Info.Chat, msg.Info.IsGroup)
	if !ok {
		utils.SendQuickButtonsOrText(
			client, msg.Info.Chat,
			"🌀 Per-Viewer Mention (`.tesper`)",
			"Pass a group ID when running from DM, or run directly inside a group.\n\nUsage:\n• `.tesper <groupID> | Halo @user 🌀`\n• `.tesper <groupID>`\n• Inside a group: `.tesper [Halo @user 🌀]`",
			"NopeBot",
			[]utils.QuickReply{
				{ID: ".getgroupid", Text: "📋 Pick Group ID"},
			},
		)
		return
	}
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// React with ✅ on the command message just like the reference bot.
	_, _ = client.SendMessage(ctx, msg.Info.Chat, client.BuildReaction(msg.Info.Chat, msg.Info.Sender, msg.Info.ID, "✅"))

	_, count, err := utils.SendPerViewerGroupMention(ctx, client, targetGroup, template, utils.DefaultMaxPerViewerMembers)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Per-viewer mention test failed (encrypted %d): %v", count, err))
		return
	}
	if targetGroup.String() != msg.Info.Chat.ToNonAD().String() {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Sent per-viewer mention to `%s` (encrypted *%d* member(s)).", targetGroup.String(), count))
	}
}

func parseGroupWhisperArgs(raw string, msg *events.Message) (targetGroup waTypes.JID, targetInput, secretText string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(trimmed, "|") {
		parts := strings.Split(trimmed, "|")
		if len(parts) >= 3 {
			gid, valid := utils.NormalizeGroupJID(parts[0], true)
			if !valid {
				return waTypes.EmptyJID, "", "", false
			}
			tUser := strings.TrimSpace(parts[1])
			msgBody := strings.TrimSpace(strings.Join(parts[2:], "|"))
			if tUser == "" || msgBody == "" {
				return waTypes.EmptyJID, "", "", false
			}
			return gid, tUser, msgBody, true
		}
		if len(parts) == 2 && msg != nil && msg.Info.IsGroup {
			tUser := strings.TrimSpace(parts[0])
			msgBody := strings.TrimSpace(parts[1])
			if tUser == "" || msgBody == "" {
				return waTypes.EmptyJID, "", "", false
			}
			return msg.Info.Chat.ToNonAD(), tUser, msgBody, true
		}
		return waTypes.EmptyJID, "", "", false
	}

	if msg == nil || !msg.Info.IsGroup {
		return waTypes.EmptyJID, "", "", false
	}
	// Inside a group without "|": support "@mention <secret>" or replying to a member with ".pm <secret>".
	ctxInfo := utils.ExtractContextInfo(msg.Message)
	if ctxInfo != nil && len(ctxInfo.GetMentionedJID()) > 0 {
		tUser := ctxInfo.GetMentionedJID()[0]
		parts := strings.SplitN(trimmed, " ", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
			return msg.Info.Chat.ToNonAD(), tUser, strings.TrimSpace(parts[1]), true
		}
	} else if ctxInfo != nil && strings.TrimSpace(ctxInfo.GetParticipant()) != "" && trimmed != "" {
		return msg.Info.Chat.ToNonAD(), strings.TrimSpace(ctxInfo.GetParticipant()), trimmed, true
	}
	return waTypes.EmptyJID, "", "", false
}

func cmdGroupWhisper(client *whatsmeow.Client, msg *events.Message, args []string) {
	raw := strings.TrimSpace(strings.Join(args, " "))
	targetGroup, targetInput, secretText, ok := parseGroupWhisperArgs(raw, msg)
	if !ok {
		conf, _ := config.LoadConfig()
		body := "Usage:\n• In a group: `.pm 628123456789 | secret message`\n• In a group: `.pm @member | secret message` or reply with `.pm secret message`\n• From DM / any chat: `.pm <groupID> | 628123456789 | secret message`\n\n_Only the target sees the secret text; everyone else in the group sees `...`._"
		if handlers.IsBotOrTenantOwner(client, msg, conf) {
			utils.SendQuickButtonsOrText(client, msg.Info.Chat, "🤫 Group Private Whisper (`.pm`)", body, "NopeBot", []utils.QuickReply{
				{ID: ".getgroupid", Text: "📋 Pick Group ID"},
			})
		} else {
			utils.SendReply(client, msg.Info.Chat, "🤫 *Group Private Whisper (`.pm`)*\n"+body)
		}
		return
	}

	if client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Prevent random DM strangers from whispering into arbitrary groups they aren't in.
	isRemote := targetGroup.String() != msg.Info.Chat.ToNonAD().String()
	if isRemote {
		conf, _ := config.LoadConfig()
		if !handlers.IsBotOrTenantOwner(client, msg, conf) && !utils.IsGroupMember(ctx, client, targetGroup, msg.Info.Sender, msg.Info.SenderAlt) {
			utils.SendReply(client, msg.Info.Chat, "⛔ You must be the bot owner or a member of that group to send a remote whisper.")
			return
		}
	}

	_, _ = client.SendMessage(ctx, msg.Info.Chat, client.BuildReaction(msg.Info.Chat, msg.Info.Sender, msg.Info.ID, "⏳"))

	_, resolvedTarget, err := utils.SendGroupPrivateWhisper(ctx, client, targetGroup, targetInput, secretText, "...")
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Group whisper failed: %v", err))
		return
	}
	_, _ = client.SendMessage(ctx, msg.Info.Chat, client.BuildReaction(msg.Info.Chat, msg.Info.Sender, msg.Info.ID, "✅"))
	if isRemote {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ Sent private whisper to `%s` inside `%s`.", resolvedTarget.ToNonAD().User, targetGroup.String()))
	}
}
