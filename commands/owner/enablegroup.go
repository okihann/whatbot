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
	"go.mau.fi/whatsmeow/types/events"
)

func init() {
	handlers.RegisterCommand(types.Command{
		Name:        "enablegroup",
		Description: "Enables all features for the current group, a specific group ID, or all groups. (Owner only)",
		Usage:       ".enablegroup [all|<groupID>]",
		Category:    "owner",
		OwnerOnly:   true,
		Execute:     executeEnableGroup,
	})
}

func enableGroupForAccount(accountID, groupID string) error {
	var firstErr error
	store := db.GetBotStore()
	if store != nil && accountID != "" {
		if err := store.SaveTenantGroupState(&db.TenantGroupState{
			AccountID:         accountID,
			GroupJID:          groupID,
			Banned:            false,
			ExplicitlyEnabled: true,
		}); err != nil {
			firstErr = err
		}
		// Clear any previously disabled categories/commands on the group config
		// without changing other linked accounts' per-account lock states.
		if gcfg, err := store.GetGroupConfig(groupID); err == nil && gcfg != nil {
			if len(gcfg.DisabledCategories) > 0 || len(gcfg.DisabledCommands) > 0 {
				gcfg.DisabledCategories = make(map[string]bool)
				gcfg.DisabledCommands = make(map[string]bool)
				_ = store.SaveGroupConfig(gcfg)
			}
		}
		return firstErr
	}

	if store != nil {
		gcfg, err := store.GetGroupConfig(groupID)
		if err != nil {
			firstErr = err
		} else {
			gcfg.Banned = false
			gcfg.ExplicitlyEnabled = true
			gcfg.WelcomeEnabled = true
			gcfg.DisabledCategories = make(map[string]bool)
			gcfg.DisabledCommands = make(map[string]bool)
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
		settings.WelcomeEnabled = true
		settings.DisabledCategories = make(map[string]bool)
		settings.DisabledCommands = make(map[string]bool)
		if err := db.SaveGroupSettings(groupID, settings); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	return firstErr
}

// executeEnableGroup enables this bot account in the current group, a specific
// target group ID (from DM or any chat), or clears All-Groups Lock with "all".
func executeEnableGroup(client *whatsmeow.Client, msg *events.Message, args []string) {
	conf, _ := config.LoadConfig()
	if !handlers.IsBotOrTenantOwner(client, msg, conf) {
		utils.SendReply(client, msg.Info.Chat, i18n.TMsg(client, msg, "err.owner_only"))
		return
	}

	accountID := clientAccountID(client)
	rawArg := strings.TrimSpace(strings.Join(args, " "))
	lowerArg := strings.ToLower(rawArg)

	if lowerArg == "all" {
		if err := setTenantGroupsDisabled(client, false); err != nil {
			fmt.Printf("Could not clear tenant GroupsDisabled flag: %v\n", err)
		}
		if store := db.GetBotStore(); store != nil && accountID != "" {
			_ = store.ClearTenantGroupStates(accountID, false, true)
		}

		seen := make(map[string]bool)
		var targets []string
		addTarget := func(gid string) {
			gid = strings.TrimSpace(gid)
			if gid == "" || seen[gid] {
				return
			}
			seen[gid] = true
			targets = append(targets, gid)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if groups, err := client.GetJoinedGroups(ctx); err == nil {
			for _, g := range groups {
				addTarget(g.JID.ToNonAD().String())
			}
		}
		if store := db.GetBotStore(); store != nil && accountID != "" {
			if states, err := store.ListTenantGroupStates(accountID); err == nil {
				for _, st := range states {
					if st != nil {
						addTarget(st.GroupJID)
					}
				}
			}
		}

		updated, failed := 0, 0
		for _, gid := range targets {
			if err := enableGroupForAccount(accountID, gid); err != nil {
				failed++
			} else {
				updated++
			}
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ *All-Groups Lock is now OFF* (`%s`).\nRe-enabled all features in *%d* group(s) (failed: *%d*).", accountID, updated, failed))
		return
	}

	// Explicit group ID mode: works from DM or any chat!
	if rawArg != "" {
		targetJID, ok := utils.NormalizeGroupJID(rawArg, true)
		if !ok {
			utils.SendQuickButtonsOrText(
				client, msg.Info.Chat,
				"⚠️ Invalid Group ID",
				fmt.Sprintf("`%s` is not a valid WhatsApp group ID.\nUsage: `.enablegroup <groupID>` or `.enablegroup all`.\nUse `.getgroupid` to pick a group interactively.", rawArg),
				"NopeBot",
				[]utils.QuickReply{
					{ID: ".getgroupid", Text: "📋 Pick Group ID"},
					{ID: ".enablegroup all", Text: "✅ Enable All Groups"},
				},
			)
			return
		}
		groupID := targetJID.String()
		if err := enableGroupForAccount(accountID, groupID); err != nil {
			utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Could not re-enable group `%s`: %v", groupID, err))
			return
		}
		groupLabel := fmt.Sprintf("`%s`", groupID)
		if client != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			if gi, err := client.GetGroupInfo(ctx, targetJID); err == nil && gi != nil && strings.TrimSpace(gi.Name) != "" {
				groupLabel = fmt.Sprintf("*%s* (`%s`)", strings.TrimSpace(gi.Name), groupID)
			}
			cancel()
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ All features have been re-enabled for %s.", groupLabel))
		return
	}

	if !msg.Info.IsGroup {
		utils.SendQuickButtonsOrText(
			client, msg.Info.Chat,
			"🔓 Enable Group",
			"Run `.enablegroup` inside a group, pass a group ID (`.enablegroup <groupID>`), or run `.enablegroup all`.",
			"NopeBot",
			[]utils.QuickReply{
				{ID: ".getgroupid", Text: "📋 Pick Group ID"},
				{ID: ".enablegroup all", Text: "✅ Enable All Groups"},
			},
		)
		return
	}

	groupID := msg.Info.Chat.ToNonAD().String()
	if err := enableGroupForAccount(accountID, groupID); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Could not re-enable group: %v", err))
		return
	}
	utils.SendReply(client, msg.Info.Chat, "✅ All features have been re-enabled for this group.")
}
