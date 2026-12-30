package handlers

import (
	"bot/ai"
	"bot/config"
	db "bot/databases"
	"bot/i18n"
	"bot/types"
	"bot/utils"
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"go.mau.fi/whatsmeow"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// This will be set by the main package at startup
var botStartTime time.Time

func BotStartTime() time.Time {
	return botStartTime
}

// Commands holds all registered bot commands keyed by primary name and lowercase aliases.
var Commands = make(map[string]types.Command)

// PrimaryCommands tracks canonical command names (excluding aliases) for accurate counts.
var PrimaryCommands = make(map[string]types.Command)

// Telemetry counters for .MsgStats / .Stats.
var (
	TotalMessagesHandled atomic.Int64
	TotalCommandsHandled atomic.Int64
	pacingMu             sync.Mutex
	lastCmdByChat        = make(map[string]time.Time)
)

// PrunePacingCache drops stale per-chat cooldown timestamps older than maxAge.
func PrunePacingCache(maxAge time.Duration) int {
	if maxAge <= 0 {
		maxAge = 30 * time.Minute
	}
	cutoff := time.Now().Add(-maxAge)
	pacingMu.Lock()
	defer pacingMu.Unlock()
	removed := 0
	for k, ts := range lastCmdByChat {
		if ts.Before(cutoff) {
			delete(lastCmdByChat, k)
			removed++
		}
	}
	return removed
}

type ReactionFunc func(client *whatsmeow.Client, msg *events.Message) bool
type InteractiveSessionFunc func(client *whatsmeow.Client, msg *events.Message) bool
type MessageMiddlewareFunc func(client *whatsmeow.Client, msg *events.Message) bool
type GroupParticipantFunc func(client *whatsmeow.Client, evt *events.GroupInfo)
type CallHandlerFunc func(client *whatsmeow.Client, evt *events.CallOffer)

var (
	reactionHandlers           []ReactionFunc
	interactiveSessionHandlers []InteractiveSessionFunc
	messageMiddlewares         []MessageMiddlewareFunc
	groupParticipantHandlers   []GroupParticipantFunc
	callHandlers               []CallHandlerFunc
)

func RegisterReactionHandler(handler ReactionFunc) {
	reactionHandlers = append(reactionHandlers, handler)
}

func RegisterInteractiveSessionHandler(handler InteractiveSessionFunc) {
	interactiveSessionHandlers = append(interactiveSessionHandlers, handler)
}

// RegisterMessageMiddleware registers a hook run on every live message before command parsing.
// Returning true stops further command processing (e.g. muted/spam/banned user).
func RegisterMessageMiddleware(handler MessageMiddlewareFunc) {
	messageMiddlewares = append(messageMiddlewares, handler)
}

func RegisterGroupParticipantHandler(handler GroupParticipantFunc) {
	groupParticipantHandlers = append(groupParticipantHandlers, handler)
}

func RegisterCallHandler(handler CallHandlerFunc) {
	callHandlers = append(callHandlers, handler)
}

// disabledGroupAllowedCommands lists owner-only commands that remain callable
// inside a disabled/banned group so owners can re-enable or manage it while
// keeping every other command (including owner tests like .ping/.help) silent.
var disabledGroupAllowedCommands = map[string]bool{
	"enablegroup":     true,
	"unbanchat":       true,
	"disableallgroup": true,
	"banchat":         true,
}

// IsGroupDisabled reports whether bot activity is disabled in groupID, either
// via a per-group Banned flag or via the linked bot tenant's global
// GroupsDisabled lock (unless the group was explicitly re-enabled).
func IsGroupDisabled(client *whatsmeow.Client, groupID string) bool {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return false
	}
	store := db.GetBotStore()
	if store == nil {
		return false
	}
	gcfg, _ := store.GetGroupConfig(groupID)
	if gcfg != nil && gcfg.Banned {
		return true
	}
	if client != nil && client.Store != nil && client.Store.ID != nil {
		if tenant, err := store.GetTenant(client.Store.ID.ToNonAD().User); err == nil && tenant != nil && tenant.GroupsDisabled {
			if gcfg == nil || !gcfg.ExplicitlyEnabled {
				return true
			}
		}
	}
	return false
}

func HandleGroupParticipant(client *whatsmeow.Client, evt *events.GroupInfo) {
	if evt != nil && IsGroupDisabled(client, evt.JID.ToNonAD().String()) {
		return
	}
	for _, h := range groupParticipantHandlers {
		h(client, evt)
	}
}

func HandleCallOffer(client *whatsmeow.Client, evt *events.CallOffer) {
	for _, h := range callHandlers {
		h(client, evt)
	}
}

// categoryEmojis maps category names to emojis for a more visual menu.
var categoryEmojis = map[string]string{
	"main": "📋", "general": "📋", "bot": "🤖", "downloader": "📥", "search": "🔎",
	"ai": "🧠", "game": "🎮", "minigame": "🕹️", "rpg": "⚔️", "xp": "🌟",
	"sticker": "🖼️", "media": "🖼️", "fun": "😂", "anime": "🌸", "animanga": "🌸",
	"waifu": "💐", "group": "👥", "group_admin": "🛡️", "group_security": "🔒",
	"tools": "🛠️", "audio": "🎵", "audiofx": "🎛️", "music": "🎧", "youtube": "▶️",
	"profile": "👤", "owner": "👑", "info": "ℹ️", "sound": "🔊",
}

// SetStartTime allows the main package to set the bot's start time.
func SetStartTime(t time.Time) {
	botStartTime = t
}

// builtinCommandAliases attaches popular Indonesian and short aliases to their
// canonical primary commands without duplicating rows in .menu.
var builtinCommandAliases = map[string][]string{
	"profile":       {"me"},
	"ping":          {"runtime"},
	"fact":          {"faktaunik"},
	"gempa":         {"infogempa"},
	"upload":        {"tourl"},
	"encode":        {"enc"},
	"decode":        {"dec"},
	"b64":           {"ebase64", "dbase64"},
	"hex":           {"ehex", "dhex"},
	"qc":            {"qcwa"},
	"soundsticker":  {"stickeraudio"},
	"getexif":       {"stickerinfo"},
	"status":        {"upsw"},
	"channelpost":   {"upchannel"},
	"selfmode":      {"self"},
	"groupmode":     {"onlygroup"},
	"setbotname":    {"setnamebot"},
	"setpp":         {"setppbot"},
	"premium":       {"addprem"},
	"gostats":       {"memori"},
	"anti-delete":   {"antidelete", "antideletepc"},
	"antivo":        {"antiviewonce"},
	"antibug":       {"antivirtex"},
	"attendance":    {"mulaiabsen", "cekabsen", "delabsen"},
	"present":       {"absen"},
	"unpinmsg":      {"unpin"},
	"joinreq":       {"reqjoin"},
	"schedulegroup": {"groupschedule"},
	"sider":         {"listpasif"},
	"mutemember":    {"mute"},
	"banchat":       {"ban"},
	"unbanchat":     {"unban"},
	"banlist":       {"listban"},
	"listwarning":   {"listwarn"},
	"warnings":      {"cekwarn"},
	"badword":       {"antibadword", "addbadword", "delbadword", "listbadword"},
	"autorespon":    {"addrespon", "delrespon", "listrespon", "resetrespon"},
	"leavegroup":    {"leave"},
}

// builtinSubcommandAliases automatically prepends the implied subcommand token
// when an action-specific alias (e.g. .dbase64, .addbadword, .mulaiabsen) is
// invoked directly.
var builtinSubcommandAliases = map[string]string{
	"ebase64":     "enc",
	"dbase64":     "dec",
	"ehex":        "enc",
	"dhex":        "dec",
	"mulaiabsen":  "start",
	"cekabsen":    "list",
	"delabsen":    "clear",
	"addbadword":  "add",
	"delbadword":  "del",
	"listbadword": "list",
	"addrespon":   "add",
	"delrespon":   "del",
	"listrespon":  "list",
	"resetrespon": "clear",
}

// RegisterCommand adds a new command (and any lowercase aliases) to the registry,
// normalizing its category into one of the 9 canonical groups and ensuring all
// owner-only commands live under the hidden "owner" category.
func RegisterCommand(cmd types.Command) {
	name := strings.ToLower(strings.TrimSpace(cmd.Name))
	if name == "" {
		return
	}
	cmd.Name = name
	cmd.Category = i18n.NormalizeCategory(cmd.Category)
	if cmd.OwnerOnly || cmd.Category == i18n.CatOwner {
		cmd.Category = i18n.CatOwner
		cmd.OwnerOnly = true
	}
	cmd.Description = i18n.CommandDescription(i18n.LangEN, cmd.Name, cmd.Description)
	if extras, ok := builtinCommandAliases[name]; ok {
		seen := make(map[string]bool, len(cmd.Aliases)+len(extras))
		for _, a := range cmd.Aliases {
			seen[strings.ToLower(strings.TrimSpace(a))] = true
		}
		for _, a := range extras {
			if !seen[a] && a != name {
				cmd.Aliases = append(cmd.Aliases, a)
				seen[a] = true
			}
		}
	}
	Commands[name] = cmd
	PrimaryCommands[name] = cmd
	for _, alias := range cmd.Aliases {
		a := strings.ToLower(strings.TrimSpace(alias))
		if a != "" && a != name {
			Commands[a] = cmd
		}
	}
	fmt.Printf("Registered command: %s\n", cmd.Name)
}

// IsCommandAvailable reports whether a command is currently enabled.
// Commands with RequiresWeb=true are automatically disabled while the HTTP web
// server is OFF and re-enabled as soon as it is turned ON.
func IsCommandAvailable(cmd types.Command) bool {
	if cmd.RequiresWeb && !ai.IsWebServerRunning() {
		return false
	}
	return true
}

// ActivePrefixes returns the accepted command prefixes for this message context
// (always supporting both "." and "/" by default, plus custom tenant/group/user prefixes).
func ActivePrefixes(client *whatsmeow.Client, msg *events.Message, conf *config.Config) []string {
	seen := map[string]bool{}
	var prefixes []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			prefixes = append(prefixes, p)
		}
	}

	if store := db.GetBotStore(); store != nil {
		if msg != nil {
			senderNum := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
			if senderNum != "" {
				if u, err := store.GetUser(senderNum); err == nil && u != nil && u.CustomPrefix != "" {
					add(u.CustomPrefix)
				}
			}
			if msg.Info.IsGroup {
				if gcfg, err := store.GetGroupConfig(msg.Info.Chat.ToNonAD().String()); err == nil && gcfg != nil && gcfg.Prefix != "" {
					add(gcfg.Prefix)
				}
			}
		}
		if client != nil && client.Store != nil && client.Store.ID != nil {
			if tenant, err := store.GetTenant(client.Store.ID.ToNonAD().User); err == nil && tenant != nil && tenant.Prefix != "" {
				add(tenant.Prefix)
			}
		}
	}

	if conf != nil && conf.Settings.Prefix != "" {
		add(conf.Settings.Prefix)
	}
	add(".")
	add("/")
	return prefixes
}

// MatchPrefix strips the first matching prefix from text.
func MatchPrefix(text string, prefixes []string) (matchedPrefix, rest string, ok bool) {
	for _, p := range prefixes {
		if strings.HasPrefix(text, p) {
			return p, strings.TrimPrefix(text, p), true
		}
	}
	return "", "", false
}

// IsBotOrTenantOwner returns true if the sender is the bot itself, a global owner,
// or the registered buyer-owner of this linked bot tenant.
func IsBotOrTenantOwner(client *whatsmeow.Client, msg *events.Message, conf *config.Config) bool {
	if utils.IsOwner(client, msg, conf) {
		return true
	}
	store := db.GetBotStore()
	if store == nil || client == nil || client.Store == nil || client.Store.ID == nil || msg == nil {
		return false
	}
	tenant, err := store.GetTenant(client.Store.ID.ToNonAD().User)
	if err != nil || tenant == nil || tenant.OwnerJID == "" {
		return false
	}
	senderNum := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt)
	return senderNum != "" && utils.NormalizeTarget(tenant.OwnerJID) == senderNum
}

// IsGroupAdmin checks whether targetJID is an admin/superadmin of groupJID.
func IsGroupAdmin(client *whatsmeow.Client, groupJID, targetJID waTypes.JID) (isAdmin, isBotAdmin bool) {
	if client == nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	gi, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil || gi == nil {
		return false, false
	}
	targetUser := targetJID.ToNonAD().User
	botUser := ""
	if client.Store != nil && client.Store.ID != nil {
		botUser = client.Store.ID.ToNonAD().User
	}
	botLID := ""
	if client.Store != nil && client.Store.LID.User != "" {
		botLID = client.Store.LID.ToNonAD().User
	}
	for _, p := range gi.Participants {
		u := p.JID.ToNonAD().User
		pn := p.PhoneNumber.ToNonAD().User
		admin := p.IsAdmin || p.IsSuperAdmin
		if !admin {
			continue
		}
		if targetUser != "" && (u == targetUser || pn == targetUser) {
			isAdmin = true
		}
		if (botUser != "" && (u == botUser || pn == botUser)) || (botLID != "" && u == botLID) {
			isBotAdmin = true
		}
	}
	return isAdmin, isBotAdmin
}

// HandleCommand processes reactions, middleware, interactive sessions, and text commands.
func HandleCommand(client *whatsmeow.Client, msg *events.Message) {
	TotalMessagesHandled.Add(1)

	conf, _ := config.LoadConfig()
	isOwner := IsBotOrTenantOwner(client, msg, conf)

	// Per-bot tenant AutoRead / SelfMode / GroupMode enforcement.
	groupDisabled := false
	if msg.Info.IsGroup {
		groupDisabled = IsGroupDisabled(client, msg.Info.Chat.ToNonAD().String())
	}

	var tenant *db.BotTenant
	if store := db.GetBotStore(); store != nil && client != nil && client.Store != nil && client.Store.ID != nil {
		tenant, _ = store.GetTenant(client.Store.ID.ToNonAD().User)
		if tenant != nil {
			if tenant.AutoRead && !msg.Info.IsFromMe && !groupDisabled {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = client.MarkRead(ctx, []waTypes.MessageID{msg.Info.ID}, msg.Info.Timestamp, msg.Info.Chat, msg.Info.Sender)
				}()
			}
			if tenant.SelfMode && !isOwner {
				return
			}
			if tenant.GroupMode && !msg.Info.IsGroup && !isOwner {
				return
			}
		}
	}

	// If this group is disabled/banned, non-owners are ignored immediately and
	// reactions, middlewares, and interactive sessions stay completely silent.
	if groupDisabled && !isOwner {
		return
	}

	// 1. Check if the message is a REACTION.
	if msg.Message.ReactionMessage != nil {
		if groupDisabled {
			return
		}
		for _, handler := range reactionHandlers {
			if handler(client, msg) {
				return
			}
		}
		return
	}

	// 2. Run registered message middlewares (group security, AFK, activity/XP, auto-respon).
	if !groupDisabled {
		for _, mw := range messageMiddlewares {
			if mw(client, msg) {
				return
			}
		}
	}

	// 3. Check if the message is part of an INTERACTIVE SESSION (menu, chat games, etc.).
	if !groupDisabled {
		for _, handler := range interactiveSessionHandlers {
			if handler(client, msg) {
				return
			}
		}
	}

	// 4. Parse text command.
	text := strings.TrimSpace(utils.GetTextFromMessage(msg.Message))
	if text == "" {
		return
	}
	jid := msg.Info.Chat

	if !groupDisabled && strings.HasPrefix(text, "->") {
		if cmd, ok := Commands["eval"]; ok {
			if !isOwner {
				utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.owner_only"))
				return
			}
			argsString := strings.TrimSpace(strings.TrimPrefix(text, "->"))
			cmd.Execute(client, msg, strings.Fields(argsString))
			TotalCommandsHandled.Add(1)
			return
		}
	}

	prefixes := ActivePrefixes(client, msg, conf)
	_, commandAndArgs, matched := MatchPrefix(text, prefixes)
	if !matched {
		return
	}
	commandAndArgs = strings.TrimSpace(commandAndArgs)
	if commandAndArgs == "" {
		return
	}

	parts := strings.SplitN(commandAndArgs, " ", 2)
	commandName := strings.ToLower(parts[0])

	var args []string
	if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
		args = []string{strings.TrimSpace(parts[1])}
	}

	cmd, ok := Commands[commandName]
	if !ok {
		return
	}
	if groupDisabled {
		if !isOwner || !disabledGroupAllowedCommands[cmd.Name] {
			return
		}
	}
	if !IsCommandAvailable(cmd) {
		utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.web_off"))
		return
	}
	if sub, hasSub := builtinSubcommandAliases[commandName]; hasSub {
		if len(args) == 0 {
			args = []string{sub}
		} else {
			args = []string{sub + " " + strings.Join(args, " ")}
		}
	}

	// Owner check
	if (cmd.Category == i18n.CatOwner || cmd.OwnerOnly) && !isOwner {
		if cmd.Name == "jadibot" {
			utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.jadibot_locked"))
		} else {
			utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.owner_only"))
		}
		return
	}

	// Group-only check
	if cmd.GroupOnly && !msg.Info.IsGroup {
		utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.group_only"))
		return
	}

	// Per-chat pacing guard
	if tenant != nil && tenant.PacingMS > 0 && !isOwner {
		chatKey := jid.ToNonAD().String()
		pacingMu.Lock()
		last := lastCmdByChat[chatKey]
		minGap := time.Duration(tenant.PacingMS) * time.Millisecond
		if time.Since(last) < minGap {
			pacingMu.Unlock()
			return
		}
		lastCmdByChat[chatKey] = time.Now()
		pacingMu.Unlock()
	}

	// Group checks: Banned chat, AdminOnly, disabled categories/commands, admin/bot-admin, NSFW
	if msg.Info.IsGroup {
		groupID := jid.ToNonAD().String()
		var gcfg *db.GroupConfig
		if store := db.GetBotStore(); store != nil {
			gcfg, _ = store.GetGroupConfig(groupID)
		}

		if gcfg != nil && gcfg.Banned && (!isOwner || !disabledGroupAllowedCommands[cmd.Name]) {
			return
		}

		senderJID := msg.Info.Sender
		senderAdmin, botAdmin := false, false
		needAdminCheck := cmd.AdminOnly || cmd.BotAdmin || (gcfg != nil && gcfg.AdminOnly)
		if needAdminCheck {
			senderAdmin, botAdmin = IsGroupAdmin(client, jid, senderJID)
			// Fallback: resolve phone number JID if LID didn't match directly
			if !senderAdmin {
				if pn := utils.ResolvePhoneNumber(client, msg.Info.Sender, msg.Info.SenderAlt); pn != "" {
					sa, ba := IsGroupAdmin(client, jid, waTypes.NewJID(pn, waTypes.DefaultUserServer))
					if sa {
						senderAdmin = true
					}
					if ba {
						botAdmin = true
					}
				}
			}
		}

		if !isOwner {
			if gcfg != nil {
				if gcfg.AdminOnly && !senderAdmin {
					return
				}
				if isCategoryDisabled(gcfg.DisabledCategories, cmd.Category) || gcfg.DisabledCommands[cmd.Name] {
					return
				}
			}
			// Legacy JSON group settings compatibility
			if legacySettings, err := db.LoadGroupSettings(jid.String()); err == nil && legacySettings != nil {
				if isCategoryDisabled(legacySettings.DisabledCategories, cmd.Category) || legacySettings.DisabledCommands[cmd.Name] {
					return
				}
			}
			if cmd.AdminOnly && !senderAdmin {
				utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.admin_only"))
				return
			}
		}

		if cmd.BotAdmin && !botAdmin {
			utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.bot_admin"))
			return
		}

		if cmd.NSFW && !isOwner {
			allowed := false
			if gcfg != nil && gcfg.NSFWEnabled {
				allowed = true
			}
			if !allowed {
				utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.nsfw_group_off"))
				return
			}
		}
	} else if cmd.NSFW && !isOwner {
		if tenant == nil || !tenant.NSFWEnabled {
			utils.SendReply(client, jid, i18n.TMsg(client, msg, "err.nsfw_bot_off"))
			return
		}
	}

	TotalCommandsHandled.Add(1)
	cmd.Execute(client, msg, args)
}

// isCategoryDisabled checks whether a canonical category is disabled in a group
// map (including backwards compatibility for legacy category keys).
func isCategoryDisabled(disabled map[string]bool, canonicalCat string) bool {
	if len(disabled) == 0 {
		return false
	}
	if disabled[canonicalCat] {
		return true
	}
	for k, v := range disabled {
		if v && i18n.NormalizeCategory(k) == canonicalCat {
			return true
		}
	}
	return false
}

// Title capitalizes the first letter of a string.
func Title(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}
