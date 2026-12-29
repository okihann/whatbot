package general

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"bot/ai"
	"bot/config"
	db "bot/databases"
	"bot/handlers"
	"bot/utils"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

type pingInfo struct {
	BotName        string
	Prefix         string
	Processing     time.Duration
	DeliveryDelta  time.Duration
	Uptime         time.Duration
	ServerTime     string
	AvailableCmds  int
	TotalCmds      int
	WebRunning     bool
	WebPort        string
	Connected      bool
	BotNumber      string
	Platform       string
	Hostname       string
	GoVersion      string
	OSArch         string
	NumCPU         int
	Mem            utils.MemorySnapshot
	MemCfg         utils.RuntimeMemoryConfig
	Storage        db.StorageUsage
	MessagesSeen   int64
	CommandsRun    int64
	Tenant         *db.BotTenant
	ActiveContacts int
}

func formatPingUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	hours := d / time.Hour
	d -= hours * time.Hour
	mins := d / time.Minute
	d -= mins * time.Minute
	secs := d / time.Second
	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm %ds", days, hours, mins, secs)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm %ds", hours, mins, secs)
	}
	if mins > 0 {
		return fmt.Sprintf("%dm %ds", mins, secs)
	}
	return fmt.Sprintf("%ds", secs)
}

func onOff(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

func renderPingReport(isOwner bool, info pingInfo) string {
	botName := strings.TrimSpace(info.BotName)
	if botName == "" {
		botName = "NopeBot"
	}
	prefix := strings.TrimSpace(info.Prefix)
	if prefix == "" {
		prefix = "."
	}

	var b strings.Builder
	statusIcon := "🟢 Online"
	if !info.Connected {
		statusIcon = "🟡 Reconnecting"
	}

	if !isOwner {
		fmt.Fprintf(&b, "🏓 *Pong! — %s*\n", botName)
		fmt.Fprintf(&b, "• Status: %s\n", statusIcon)
		fmt.Fprintf(&b, "• Response: `%s` (delivery `%s`)\n", info.Processing, info.DeliveryDelta)
		fmt.Fprintf(&b, "• Uptime: `%s`\n", formatPingUptime(info.Uptime))
		fmt.Fprintf(&b, "• Commands: `%d` ready • Prefix: `%s`\n", info.AvailableCmds, prefix)
		fmt.Fprintf(&b, "• Web UI: `%s`\n", onOff(info.WebRunning))
		if info.ServerTime != "" {
			fmt.Fprintf(&b, "• Time: `%s`", info.ServerTime)
		}
		return strings.TrimSpace(b.String())
	}

	// Owner full diagnostics view.
	fmt.Fprintf(&b, "🏓 *Pong! — %s (Owner Diagnostics)*\n\n", botName)

	b.WriteString("⚡ *Latency & Connection*\n")
	fmt.Fprintf(&b, "• Status: %s", statusIcon)
	if info.BotNumber != "" {
		fmt.Fprintf(&b, " (`%s`)", info.BotNumber)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "• Processing: `%s` • Delivery: `%s`\n", info.Processing, info.DeliveryDelta)
	fmt.Fprintf(&b, "• Uptime: `%s`\n", formatPingUptime(info.Uptime))
	if info.ServerTime != "" {
		fmt.Fprintf(&b, "• Server Time: `%s`\n", info.ServerTime)
	}
	if info.Platform != "" {
		fmt.Fprintf(&b, "• Client Mode: `%s`\n", info.Platform)
	}

	b.WriteString("\n🧠 *Memory (RAM)*\n")
	if info.Mem.RSSBytes > 0 {
		fmt.Fprintf(&b, "• OS Process RSS: `%.1f MB`\n", float64(info.Mem.RSSBytes)/(1024*1024))
	}
	fmt.Fprintf(&b, "• Go Heap: `%.1f MB` alloc / `%.1f MB` in-use / `%.1f MB` sys\n",
		float64(info.Mem.HeapAlloc)/(1024*1024),
		float64(info.Mem.HeapInuse)/(1024*1024),
		float64(info.Mem.Sys)/(1024*1024),
	)
	fmt.Fprintf(&b, "• Heap Idle: `%.1f MB` (released `%.1f MB`)\n",
		float64(info.Mem.HeapIdle)/(1024*1024),
		float64(info.Mem.HeapReleased)/(1024*1024),
	)
	fmt.Fprintf(&b, "• MsgCache: `%d` msgs (`%.1f MB` media)\n",
		info.Mem.MsgCacheN,
		float64(info.Mem.MsgCacheData)/(1024*1024),
	)
	if info.MemCfg.AutoCleanupOff {
		fmt.Fprintf(&b, "• Auto-RAM: `OFF` (limit `%d MB`, GOGC `%d`)\n", info.MemCfg.MemoryLimitMB, info.MemCfg.GOGC)
	} else {
		fmt.Fprintf(&b, "• Auto-RAM: every `%s` (limit `%d MB`, GOGC `%d`)\n", info.MemCfg.CleanupEvery, info.MemCfg.MemoryLimitMB, info.MemCfg.GOGC)
	}

	b.WriteString("\n⚙️ *Runtime & Host*\n")
	fmt.Fprintf(&b, "• Go: `%s` • OS/Arch: `%s` • CPUs: `%d`\n", info.GoVersion, info.OSArch, info.NumCPU)
	fmt.Fprintf(&b, "• Goroutines: `%d` • GC Cycles: `%d`\n", info.Mem.Goroutines, info.Mem.NumGC)
	if info.Hostname != "" {
		fmt.Fprintf(&b, "• Host: `%s`\n", info.Hostname)
	}

	b.WriteString("\n💾 *Storage*\n")
	fmt.Fprintf(&b, "• Total Managed: `%s`\n", db.FormatBytes(info.Storage.TotalBytes))
	fmt.Fprintf(&b, "• DBs: session `%s` • webchat `%s` • botdata `%s`\n",
		db.FormatBytes(info.Storage.SessionDBBytes),
		db.FormatBytes(info.Storage.WebChatDBBytes),
		db.FormatBytes(info.Storage.BotDataDBBytes),
	)
	fmt.Fprintf(&b, "• WebMedia: `%s` (`%d` files) • Temp: `%s` • BinCache: `%s`\n",
		db.FormatBytes(info.Storage.WebMediaBytes),
		info.Storage.WebMediaFiles,
		db.FormatBytes(info.Storage.TempBytes),
		db.FormatBytes(info.Storage.BinCacheBytes),
	)

	b.WriteString("\n🤖 *Bot Telemetry*\n")
	fmt.Fprintf(&b, "• Commands: `%d` available / `%d` total • Prefix: `%s`\n", info.AvailableCmds, info.TotalCmds, prefix)
	fmt.Fprintf(&b, "• Session Activity: `%d` msgs • `%d` cmds\n", info.MessagesSeen, info.CommandsRun)
	if info.WebRunning {
		fmt.Fprintf(&b, "• Web Server: `ON` (`%s`)\n", info.WebPort)
	} else {
		b.WriteString("• Web Server: `OFF`\n")
	}
	if info.Tenant != nil {
		fmt.Fprintf(&b, "• Flags: Self `%s` • GroupOnly `%s` • AutoRead `%s` • RejectCall `%s` • NSFW `%s`",
			onOff(info.Tenant.SelfMode),
			onOff(info.Tenant.GroupMode),
			onOff(info.Tenant.AutoRead),
			onOff(info.Tenant.RejectCall),
			onOff(info.Tenant.NSFWEnabled),
		)
	}

	return strings.TrimSpace(b.String())
}

func cmdPing(client *whatsmeow.Client, msg *events.Message, args []string) {
	start := time.Now()
	conf, _ := config.LoadConfig()
	isOwner := handlers.IsBotOrTenantOwner(client, msg, conf)

	botName := "NopeBot"
	prefix := "."
	if conf != nil {
		if strings.TrimSpace(conf.Settings.BotName) != "" {
			botName = strings.TrimSpace(conf.Settings.BotName)
		}
		if strings.TrimSpace(conf.Settings.Prefix) != "" {
			prefix = strings.TrimSpace(conf.Settings.Prefix)
		}
	}

	availCmds := 0
	for _, cmd := range handlers.PrimaryCommands {
		if handlers.IsCommandAvailable(cmd) {
			availCmds++
		}
	}

	msgAge := time.Since(msg.Info.Timestamp).Round(time.Millisecond)
	if msgAge < 0 {
		msgAge = 0
	}

	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		loc = time.UTC
	}
	nowStr := time.Now().In(loc).Format("02 Jan 2006 15:04:05 MST")

	connected := client != nil && client.IsConnected()
	botNum := ""
	if client != nil && client.Store != nil && client.Store.ID != nil {
		botNum = client.Store.ID.ToNonAD().User
	}

	info := pingInfo{
		BotName:       botName,
		Prefix:        prefix,
		DeliveryDelta: msgAge,
		Uptime:        time.Since(handlers.BotStartTime()),
		ServerTime:    nowStr,
		AvailableCmds: availCmds,
		TotalCmds:     len(handlers.PrimaryCommands),
		WebRunning:    ai.IsWebServerRunning(),
		WebPort:       ai.AppConfig.ServerPort,
		Connected:     connected,
		BotNumber:     botNum,
		Platform:      "Android Companion",
	}

	if isOwner {
		host, _ := os.Hostname()
		info.Hostname = host
		info.GoVersion = runtime.Version()
		info.OSArch = runtime.GOOS + "/" + runtime.GOARCH
		info.NumCPU = runtime.NumCPU()
		info.Mem = utils.ReadMemorySnapshot()
		info.MemCfg = utils.GetRuntimeMemoryConfig()
		info.Storage = db.MeasureStorage("db")
		info.MessagesSeen = handlers.TotalMessagesHandled.Load()
		info.CommandsRun = handlers.TotalCommandsHandled.Load()
		if store := db.GetBotStore(); store != nil && botNum != "" {
			if t, err := store.GetTenant(botNum); err == nil && t != nil {
				info.Tenant = t
				if strings.TrimSpace(t.BotName) != "" {
					info.BotName = strings.TrimSpace(t.BotName)
				}
			}
		}
	}

	info.Processing = time.Since(start).Round(time.Microsecond)
	utils.SendReply(client, msg.Info.Chat, renderPingReport(isOwner, info))
}
