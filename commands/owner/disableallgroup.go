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
	"time"

	"go.mau.fi/whatsmeow"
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

func disableGroupInStores(groupID string, categories []string) error {
	var firstErr error

	// 1. Primary SQLite BotStore (used by handlers, welcome/leave, and groupadmin).
	if store := db.GetBotStore(); store != nil {
		gcfg, err := store.GetGroupConfig(groupID)
		if err != nil {
			firstErr = err
		} else {
			gcfg.Banned = true
			gcfg.WelcomeEnabled = false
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

	// 2. Legacy JSON group settings (kept in sync for backwards compatibility).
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

// executeDisableAllGroup disables all categories, bans non-owner chat commands,
// and turns off welcome messages in every joined group.
func executeDisableAllGroup(client *whatsmeow.Client, msg *events.Message, args []string) {
	conf, _ := config.LoadConfig()
	if !handlers.IsBotOrTenantOwner(client, msg, conf) {
		utils.SendReply(client, msg.Info.Chat, i18n.TMsg(client, msg, "err.owner_only"))
		return
	}

	utils.SendReply(client, msg.Info.Chat, "⏳ Disabling bot features across all joined groups...")

	categories := allCommandCategories()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	groups, err := client.GetJoinedGroups(ctx)
	if err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Could not retrieve joined groups: %v", err))
		return
	}

	if len(groups) == 0 {
		utils.SendReply(client, msg.Info.Chat, "ℹ️ This bot is not in any groups right now.")
		return
	}

	var updatedCount int
	var errorCount int
	for _, group := range groups {
		groupID := group.JID.ToNonAD().String()
		if err := disableGroupInStores(groupID, categories); err != nil {
			fmt.Printf("Could not disable group %s: %v\n", groupID, err)
			errorCount++
			continue
		}
		updatedCount++
	}

	reply := fmt.Sprintf("✅ Disabled bot features in *%d* group(s) (failed: *%d*).\n_Note: Owners can still run `.enablegroup` inside a group or `.enablegroup all` to re-enable._", updatedCount, errorCount)
	utils.SendReply(client, msg.Info.Chat, reply)
}
