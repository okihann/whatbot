package general

import (
	"strings"
	"testing"
	"time"

	db "bot/databases"
	"bot/utils"
)

func TestRenderPingReportUserVsOwner(t *testing.T) {
	info := pingInfo{
		BotName:       "NopeBot",
		Prefix:        ".",
		Processing:    450 * time.Microsecond,
		DeliveryDelta: 120 * time.Millisecond,
		Uptime:        26*time.Hour + 14*time.Minute + 5*time.Second,
		ServerTime:    "29 Dec 2026 16:30:00 WIB",
		AvailableCmds: 140,
		TotalCmds:     152,
		WebRunning:    false,
		WebPort:       ":8080",
		Connected:     true,
		BotNumber:     "628123456789",
		Platform:      "Android Companion",
		Hostname:      "prod-vps-01",
		GoVersion:     "go1.26.0",
		OSArch:        "linux/amd64",
		NumCPU:        4,
		Mem: utils.MemorySnapshot{
			RSSBytes:     48 * 1024 * 1024,
			HeapAlloc:    18 * 1024 * 1024,
			HeapInuse:    24 * 1024 * 1024,
			HeapIdle:     6 * 1024 * 1024,
			HeapReleased: 4 * 1024 * 1024,
			Sys:          36 * 1024 * 1024,
			NumGC:        12,
			Goroutines:   28,
			MsgCacheN:    42,
			MsgCacheData: 2 * 1024 * 1024,
		},
		MemCfg: utils.RuntimeMemoryConfig{
			GOGC:          50,
			MemoryLimitMB: 96,
			CleanupEvery:  5 * time.Minute,
		},
		Storage: db.StorageUsage{
			TotalBytes:     12 * 1024 * 1024,
			SessionDBBytes: 1 * 1024 * 1024,
			WebChatDBBytes: 2 * 1024 * 1024,
			BotDataDBBytes: 512 * 1024,
			WebMediaBytes:  4 * 1024 * 1024,
			WebMediaFiles:  9,
		},
		MessagesSeen: 320,
		CommandsRun:  45,
		Tenant: &db.BotTenant{
			SelfMode:   false,
			GroupMode:  false,
			AutoRead:   true,
			RejectCall: true,
		},
	}

	userView := renderPingReport(false, info)
	for _, want := range []string{"Pong! — NopeBot", "Online", "1d 2h 14m 5s", "`140` ready", "Web UI: `OFF`"} {
		if !strings.Contains(userView, want) {
			t.Errorf("user ping output missing %q:\n%s", want, userView)
		}
	}
	for _, secret := range []string{"Owner Diagnostics", "OS Process RSS", "prod-vps-01", "628123456789", "Total Managed", "Self `OFF`"} {
		if strings.Contains(userView, secret) {
			t.Errorf("user ping output must not leak owner detail %q:\n%s", secret, userView)
		}
	}

	ownerView := renderPingReport(true, info)
	for _, want := range []string{
		"Owner Diagnostics",
		"628123456789",
		"OS Process RSS: `48.0 MB`",
		"Go Heap:",
		"Auto-RAM: every `5m0s`",
		"prod-vps-01",
		"Total Managed:",
		"Session Activity: `320` msgs • `45` cmds",
		"AutoRead `ON`",
	} {
		if !strings.Contains(ownerView, want) {
			t.Errorf("owner ping output missing %q:\n%s", want, ownerView)
		}
	}
}
