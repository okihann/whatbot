package botcmd

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"bot/config"
	"bot/handlers"
	"bot/session"
	"bot/types"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	groupPickerSessionType = "getgroupid"
	groupPickerPageSize    = 15
)

type groupPickerEntry struct {
	JID          string
	Name         string
	Kind         string // "regular", "community", "announce", "subgroup"
	Members      int
	Disabled     bool
	IsCurrentGrp bool
}

type groupPickerSession struct {
	Entries []groupPickerEntry
	Prefix  string
}

func init() {
	handlers.RegisterCommand(types.Command{
		Name:        "getgroupid",
		Aliases:     []string{"gids", "pickgroup", "findgroup"},
		Category:    "owner",
		OwnerOnly:   true,
		Description: "Open an interactive menu to browse, search, and copy WhatsApp group IDs with quick actions. Usage: .getgroupid [search|page]",
		Usage:       ".getgroupid [search|page]",
		Execute:     cmdGetGroupID,
	})
	handlers.RegisterInteractiveSessionHandler(handleGetGroupIDReply)
}

func activeCommandPrefix() string {
	if conf, err := config.LoadConfig(); err == nil && conf != nil && strings.TrimSpace(conf.Settings.Prefix) != "" {
		return strings.TrimSpace(conf.Settings.Prefix)
	}
	return "."
}

func classifyGroupEntry(client *whatsmeow.Client, g *waTypes.GroupInfo, currentChat string) groupPickerEntry {
	gid := g.JID.ToNonAD().String()
	name := strings.TrimSpace(g.Name)
	if name == "" {
		name = g.JID.User
	}
	kind := "regular"
	switch {
	case g.IsParent:
		kind = "community"
	case g.IsDefaultSubGroup:
		kind = "announce"
	case g.LinkedParentJID.User != "":
		kind = "subgroup"
	}
	members := g.ParticipantCount
	if members == 0 {
		members = len(g.Participants)
	}
	return groupPickerEntry{
		JID:          gid,
		Name:         name,
		Kind:         kind,
		Members:      members,
		Disabled:     handlers.IsGroupDisabled(client, gid),
		IsCurrentGrp: currentChat != "" && gid == currentChat,
	}
}

func groupKindBadge(kind string) string {
	switch kind {
	case "community":
		return "🏘️ Community"
	case "announce":
		return "📢 Announcements"
	case "subgroup":
		return "🔗 Sub-group"
	default:
		return "👥 Group"
	}
}

func truncatePickerLabel(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes-1]) + "…"
}

func sendGroupDetailCard(client *whatsmeow.Client, chatJID waTypes.JID, entry groupPickerEntry, prefix string) {
	statusText := "✅ Enabled"
	if entry.Disabled {
		statusText = "🔒 Disabled"
	}

	body := fmt.Sprintf(
		"📌 *%s*\n• Type: %s\n• Status: *%s*\n• Members: `%d`\n• Group ID:\n`%s`\n\n*Ready-to-use commands:*\n• `%senablegroup %s`\n• `%stesper %s | Halo @user 🌀`\n• `%spm %s | 628xxx | secret message`",
		entry.Name,
		groupKindBadge(entry.Kind),
		statusText,
		entry.Members,
		entry.JID,
		prefix, entry.JID,
		prefix, entry.JID,
		prefix, entry.JID,
	)

	btns := []utils.InteractiveButton{
		{
			Name:        "cta_copy",
			DisplayText: "📋 Copy Group ID",
			ID:          "copy_gid_" + entry.JID,
			CopyCode:    entry.JID,
		},
		{
			Name:        "quick_reply",
			DisplayText: "✅ Enable Group",
			ID:          prefix + "enablegroup " + entry.JID,
		},
		{
			Name:        "quick_reply",
			DisplayText: "🌀 Test .tesper",
			ID:          prefix + "tesper " + entry.JID + " | Halo @user 🌀",
		},
		{
			Name:        "quick_reply",
			DisplayText: "📋 Back to Groups",
			ID:          prefix + "getgroupid",
		},
	}

	if _, err := utils.SendInteractiveButtons(client, chatJID, "🆔 Group ID Details", body, "NopeBot Group Picker", btns, utils.InteractiveOptions{}); err != nil {
		utils.SendReply(client, chatJID, body)
	}
}

func cmdGetGroupID(client *whatsmeow.Client, msg *events.Message, args []string) {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}

	prefix := activeCommandPrefix()
	raw := strings.TrimSpace(strings.Join(args, " "))
	fields := strings.Fields(raw)

	// Subcommand: .getgroupid pick <groupID> (invoked when tapping a row from the interactive menu)
	if len(fields) >= 2 && strings.EqualFold(fields[0], "pick") {
		targetJID, ok := utils.NormalizeGroupJID(fields[1], true)
		if !ok {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("⚠️ Invalid group ID `%s`.", fields[1]))
			return
		}
		entry := groupPickerEntry{
			JID:      targetJID.String(),
			Name:     targetJID.User,
			Kind:     "regular",
			Disabled: handlers.IsGroupDisabled(client, targetJID.String()),
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		if gi, err := client.GetGroupInfo(ctx, targetJID); err == nil && gi != nil {
			entry = classifyGroupEntry(client, gi, msg.Info.Chat.ToNonAD().String())
		}
		cancel()
		sendGroupDetailCard(client, msg.Info.Chat, entry, prefix)
		return
	}

	// Parse optional page number or search filter.
	page := 1
	search := ""
	if len(fields) >= 2 && strings.EqualFold(fields[0], "page") {
		if p, err := strconv.Atoi(fields[1]); err == nil && p > 0 {
			page = p
		}
		if len(fields) > 2 {
			search = strings.TrimSpace(strings.Join(fields[2:], " "))
		}
	} else if len(fields) == 1 {
		if p, err := strconv.Atoi(fields[0]); err == nil && p > 0 {
			page = p
		} else {
			search = fields[0]
		}
	} else if len(fields) > 1 {
		// Check if last token is a page number after a search term, otherwise treat whole arg as search.
		search = raw
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	groups, err := client.GetJoinedGroups(ctx)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Could not fetch joined groups: %v", err))
		return
	}
	if len(groups) == 0 {
		utils.SendReply(client, msg.Info.Chat, "ℹ️ This bot account is not in any groups right now.")
		return
	}

	currentChat := ""
	if msg.Info.IsGroup {
		currentChat = msg.Info.Chat.ToNonAD().String()
	}
	searchLower := strings.ToLower(search)

	entries := make([]groupPickerEntry, 0, len(groups))
	regularTotal := 0
	communityTotal := 0
	for _, g := range groups {
		e := classifyGroupEntry(client, g, currentChat)
		if e.Kind == "regular" {
			regularTotal++
		} else {
			communityTotal++
		}
		if searchLower != "" {
			if !strings.Contains(strings.ToLower(e.Name), searchLower) && !strings.Contains(strings.ToLower(e.JID), searchLower) {
				continue
			}
		}
		entries = append(entries, e)
	}

	if len(entries) == 0 {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("🔎 No groups matched `%s`.", search))
		return
	}

	// Sort: current group first, then regular groups before community shells, then alphabetical.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsCurrentGrp != entries[j].IsCurrentGrp {
			return entries[i].IsCurrentGrp
		}
		regI := entries[i].Kind == "regular"
		regJ := entries[j].Kind == "regular"
		if regI != regJ {
			return regI
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	totalPages := (len(entries) + groupPickerPageSize - 1) / groupPickerPageSize
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * groupPickerPageSize
	end := start + groupPickerPageSize
	if end > len(entries) {
		end = len(entries)
	}
	pageEntries := entries[start:end]

	var regRows, commRows []utils.SelectRow
	var previewLines []string
	for i, e := range pageEntries {
		num := i + 1
		stateIcon := "✅"
		if e.Disabled {
			stateIcon = "🔒"
		}
		title := truncatePickerLabel(fmt.Sprintf("%d. %s", num, e.Name), 48)
		desc := fmt.Sprintf("%s %s • %d members", stateIcon, e.JID, e.Members)
		row := utils.SelectRow{
			Title:       title,
			Description: desc,
			ID:          prefix + "getgroupid pick " + e.JID,
		}
		if e.Kind == "regular" {
			regRows = append(regRows, row)
		} else {
			commRows = append(commRows, row)
		}
		previewLines = append(previewLines, fmt.Sprintf("%d. %s *%s* (`%s`)", num, stateIcon, truncatePickerLabel(e.Name, 36), e.JID))
	}

	var sections []utils.SelectSection
	if len(regRows) > 0 {
		sections = append(sections, utils.SelectSection{
			Title: fmt.Sprintf("👥 Regular Groups (%d)", len(regRows)),
			Rows:  regRows,
		})
	}
	if len(commRows) > 0 {
		sections = append(sections, utils.SelectSection{
			Title: fmt.Sprintf("🏘️ Communities & Announcements (%d)", len(commRows)),
			Rows:  commRows,
		})
	}

	var extraButtons []utils.InteractiveButton
	if page > 1 {
		prevCmd := fmt.Sprintf("%sgetgroupid page %d", prefix, page-1)
		if search != "" {
			prevCmd += " " + search
		}
		extraButtons = append(extraButtons, utils.InteractiveButton{
			Name:        "quick_reply",
			DisplayText: "◀ Prev Page",
			ID:          prevCmd,
		})
	}
	if page < totalPages {
		nextCmd := fmt.Sprintf("%sgetgroupid page %d", prefix, page+1)
		if search != "" {
			nextCmd += " " + search
		}
		extraButtons = append(extraButtons, utils.InteractiveButton{
			Name:        "quick_reply",
			DisplayText: "Next Page ▶",
			ID:          nextCmd,
		})
	}

	var body strings.Builder
	if search != "" {
		fmt.Fprintf(&body, "🔎 Filter: *%s* — showing *%d* match(es) (Page *%d/%d*)\n", search, len(entries), page, totalPages)
	} else {
		fmt.Fprintf(&body, "Found *%d* group(s) (*%d* regular, *%d* community) — Page *%d/%d*\n", len(entries), regularTotal, communityTotal, page, totalPages)
	}
	body.WriteString("Tap *Pick a Group* below (or reply with a number `1-" + strconv.Itoa(len(pageEntries)) + "`) to copy its ID & run `.enablegroup` / `.tesper` / `.pm`:\n\n")
	body.WriteString(strings.Join(previewLines, "\n"))

	footer := fmt.Sprintf("Tip: %sgetgroupid <name> to search • ✅ Enabled | 🔒 Disabled", prefix)
	resp, sendErr := utils.SendSingleSelectOrText(
		client,
		msg.Info.Chat,
		"🆔 Group ID Picker",
		body.String(),
		footer,
		"📋 Pick a Group",
		sections,
		extraButtons,
	)
	if sendErr == nil && resp.ID != "" {
		session.StoreInteractiveSession(resp.ID, &session.InteractiveSession{
			Type:   groupPickerSessionType,
			UserID: msg.Info.Sender.ToNonAD().String(),
			Data: &groupPickerSession{
				Entries: pageEntries,
				Prefix:  prefix,
			},
		})
	}
}

func handleGetGroupIDReply(client *whatsmeow.Client, msg *events.Message) bool {
	ctxInfo := utils.ExtractContextInfo(msg.Message)
	if ctxInfo == nil || ctxInfo.StanzaID == nil {
		return false
	}
	targetID := ctxInfo.GetStanzaID()
	sess, ok := session.GetInteractiveSession(targetID)
	if !ok || sess.Type != groupPickerSessionType {
		return false
	}
	st, ok := sess.Data.(*groupPickerSession)
	if !ok || len(st.Entries) == 0 {
		return false
	}

	replyText := strings.TrimSpace(utils.GetTextFromMessage(msg.Message))
	choice, err := strconv.Atoi(replyText)
	if err != nil || choice < 1 || choice > len(st.Entries) {
		return false
	}

	session.ResetSessionTimer(targetID)
	sendGroupDetailCard(client, msg.Info.Chat, st.Entries[choice-1], st.Prefix)
	return true
}
