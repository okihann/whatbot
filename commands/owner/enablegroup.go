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
		Description: "Enables all features for the current group (or all groups with '.enablegroup all'). (Owner only)",
		Usage:       ".enablegroup [all]",
		Category:    "owner",
		OwnerOnly:   true,
		Execute:     executeEnableGroup,
	})
}

func enableGroupInStores(groupID string) error {
	var firstErr error

	if store := db.GetBotStore(); store != nil {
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

// executeEnableGroup enables all categories and welcome messages in the current
// group, or clears the All-Groups Lock and re-enables every group with "all".
func executeEnableGroup(client *whatsmeow.Client, msg *events.Message, args []string) {
	conf, _ := config.LoadConfig()
	if !handlers.IsBotOrTenantOwner(client, msg, conf) {
		utils.SendReply(client, msg.Info.Chat, i18n.TMsg(client, msg, "err.owner_only"))
		return
	}

	arg := strings.ToLower(strings.TrimSpace(strings.Join(args, " ")))
	if arg == "all" {
		if err := setTenantGroupsDisabled(client, false); err != nil {
			fmt.Printf("Could not clear tenant GroupsDisabled flag: %v\n", err)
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
		if store := db.GetBotStore(); store != nil {
			if existing, err := store.ListAllGroupConfigs(); err == nil {
				for _, gcfg := range existing {
					if gcfg != nil {
						addTarget(gcfg.GroupJID)
					}
				}
			}
		}

		updated, failed := 0, 0
		for _, gid := range targets {
			if err := enableGroupInStores(gid); err != nil {
				failed++
			} else {
				updated++
			}
		}
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("✅ *All-Groups Lock is now OFF.*\nRe-enabled all features in *%d* group(s) (failed: *%d*).", updated, failed))
		return
	}

	if !msg.Info.IsGroup {
		utils.SendReply(client, msg.Info.Chat, "This command can only be used in groups (or run `.enablegroup all`).")
		return
	}

	groupID := msg.Info.Chat.ToNonAD().String()
	if err := enableGroupInStores(groupID); err != nil {
		utils.SendReply(client, msg.Info.Chat, fmt.Sprintf("❌ Could not re-enable group: %v", err))
		return
	}
	utils.SendReply(client, msg.Info.Chat, "✅ All features have been re-enabled for this group.")
}
