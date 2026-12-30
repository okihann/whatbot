package owner

import (
	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/i18n"
	"bot/types"
	"bot/utils"
	"context"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waTypes "go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func init() {
	handlers.RegisterCommand(types.Command{
		Name:        "disableallgroup",
		Description: "Disables all features in every group. (Owner only)",
		Category:    "owner",
		OwnerOnly:   true,
		Execute:     executeDisableAllGroup,
	})
}

func clientAccountID(client *whatsmeow.Client) string {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return ""
	}
	return client.Store.ID.ToNonAD().User
}

func allCommandCategories() []string {
	seen := make(map[string]bool)
	var out []string
	add := func(cat string) {
		c := i18n.NormalizeCategory(cat)
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		out = append(out, c)
	}
	for _, meta := range i18n.CanonicalCategoryList {
		add(meta.Key)
	}
	for _, cmd := range handlers.Commands {
		add(cmd.Category)
	}
	return out
}

func setTenantGroupsDisabled(client *whatsmeow.Client, disabled bool) error {
	store := db.GetBotStore()
	accountID := clientAccountID(client)
	if store == nil || accountID == "" {
		return nil
	}
	t, err := store.GetTenant(accountID)
	if err != nil {
		return err
	}
	if t == nil {
		t = &db.BotTenant{AccountID: accountID, BotName: "NopeBot", JadiBotLocked: true}
	}
	t.GroupsDisabled = disabled
	return store.SaveTenant(t)
}

func disableGroupForAccount(accountID, groupID string, categories []string) error {
	var firstErr error
	store := db.GetBotStore()
	if store != nil && accountID != "" {
		if err := store.SaveTenantGroupState(&db.TenantGroupState{
			AccountID:         accountID,
			GroupJID:          groupID,
			Banned:            true,
			ExplicitlyEnabled: false,
		}); err != nil {
			firstErr = err
		}
		return firstErr
	}

	// Single-account / legacy fallback when no accountID is available.
	if store != nil {
		gcfg, err := store.GetGroupConfig(groupID)
		if err != nil {
			firstErr = err
		} else {
			gcfg.Banned = true
			gcfg.ExplicitlyEnabled = false
			gcfg.WelcomeEnabled = false
			gcfg.GoodbyeEnabled = false
			if gcfg.DisabledCategories == nil {
				gcfg.DisabledCategories = make(map[string]bool)
			}
			for _, cat := range categories {
				gcfg.DisabledCategories[cat] = true
			}
			if err := store.SaveGroupConfig(gcfg); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}

	settings, err := db.LoadGroupSettings(groupID)
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
	} else {
		settings.WelcomeEnabled = false
		if settings.DisabledCategories == nil {
			settings.DisabledCategories = make(map[string]bool)
		}
		for _, cat := range categories {
			settings.DisabledCategories[cat] = true
		}
		if err := db.SaveGroupSettings(groupID, settings); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	return firstErr
}

func classifyJoinedGroup(g *waTypes.GroupInfo) (kind string, label string) {
	if g == nil {
		return "regular", "Unknown"
	}
	name := strings.TrimSpace(g.Name)
	if name == "" {
		name = g.JID.User
	}
	switch {
	case g.IsParent:
		return "community", name + " _(Community)_"
	case g.IsDefaultSubGroup:
		return "community", name + " _(Community Announcements)_"
	case g.LinkedParentJID.User != "":
		return "community", name + " _(Community Sub-group)_"
	case g.Suspended:
		return "regular", name + " _(Suspended)_"
	default:
		return "regular", name
	}
}

// executeDisableAllGroup turns on this account's All-Groups Lock and disables
// all bot responses in every group for this linked account without affecting
// other linked bot accounts.
func executeDisableAllGroup(client *whatsmeow.Client, msg *events.Message, args []string) {
	conf, _ := config.LoadConfig()
	if !handlers.IsBotOrTenantOwner(client, msg, conf) {
		utils.SendReply(client, msg.Info.Chat, i18n.TMsg(client, msg, "err.owner_only"))
		return
	}

	utils.SendReply(client, msg.Info.Chat, "⏳ Disabling bot features across all groups for this account...")

	accountID := clientAccountID(client)
	if err := setTenantGroupsDisabled(client, true); err != nil {
		fmt.Printf("Could not persist tenant GroupsDisabled flag: %v\n", err)
	}
	if store := db.GetBotStore(); store != nil && accountID != "" {
		// Clear any previous per-group explicit unlocks for THIS account only.
		_ = store.ClearTenantGroupStates(accountID, true, false)
	}

	categories := allCommandCategories()
	seen := make(map[string]bool)
	var allTargets []string
	addTarget := func(gid string) {
		gid = strings.TrimSpace(gid)
		if gid == "" || seen[gid] {
			return
		}
		seen[gid] = true
		allTargets = append(allTargets, gid)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	groups, fetchErr := client.GetJoinedGroups(ctx)

	regularCount := 0
	communityCount := 0
	var groupLines []string
	if fetchErr == nil {
		for _, g := range groups {
			gid := g.JID.ToNonAD().String()
			addTarget(gid)
			kind, label := classifyJoinedGroup(g)
			if kind == "community" {
				communityCount++
			} else {
				regularCount++
			}
			if len(groupLines) < 12 {
				groupLines = append(groupLines, "• "+label)
			}
		}
	}

	if msg.Info.IsGroup {
		addTarget(msg.Info.Chat.ToNonAD().String())
	}

	updatedCount := 0
	errorCount := 0
	for _, gid := range allTargets {
		if err := disableGroupForAccount(accountID, gid, categories); err != nil {
			fmt.Printf("Could not disable group %s: %v\n", gid, err)
			errorCount++
			continue
		}
		updatedCount++
	}

	var b strings.Builder
	if accountID != "" {
		fmt.Fprintf(&b, "✅ *All-Groups Lock is now ON* (`%s`).\n", accountID)
	} else {
		b.WriteString("✅ *All-Groups Lock is now ON.*\n")
	}
	if fetchErr != nil {
		fmt.Fprintf(&b, "• Global lock enabled (WhatsApp group list fetch failed: `%v`, locked: *%d*).\n", fetchErr, updatedCount)
	} else {
		fmt.Fprintf(&b, "• WhatsApp reported *%d* joined group JID(s): *%d* regular", len(groups), regularCount)
		if communityCount > 0 {
			fmt.Fprintf(&b, " + *%d* community/announcement", communityCount)
		}
		fmt.Fprintf(&b, " (disabled: *%d*, failed: *%d*).\n", updatedCount, errorCount)
	}
	if len(groupLines) > 0 {
		b.WriteString("\n*Joined groups returned by WhatsApp:*\n")
		b.WriteString(strings.Join(groupLines, "\n"))
		if len(groups) > len(groupLines) {
			fmt.Fprintf(&b, "\n• _...and %d more_", len(groups)-len(groupLines))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n_This bot account is now completely silent in ALL groups (including newly joined groups and normal owner commands). Use `.enablegroup` inside a group or `.enablegroup all` to re-enable._")
	utils.SendReply(client, msg.Info.Chat, b.String())
}
