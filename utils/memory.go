package utils

import (
	"bot/config"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultRAMLimitMB         = 96
	DefaultGOGC               = 50
	DefaultRAMCleanupInterval = 5 * time.Minute
)

// MemorySnapshot captures Go heap metrics alongside real OS RSS (on Linux).
type MemorySnapshot struct {
	RSSBytes     uint64
	HeapAlloc    uint64
	HeapInuse    uint64
	HeapIdle     uint64
	HeapReleased uint64
	Sys          uint64
	NumGC        uint32
	Goroutines   int
	MsgCacheN    int
	MsgCacheData int64
}

// RAMCleanupResult reports memory before and after a cleanup pass.
type RAMCleanupResult struct {
	Before          MemorySnapshot
	After           MemorySnapshot
	MsgMediaFreed   int64
	HooksExecuted   int
	Aggressive      bool
	DurationElapsed time.Duration
}

// RuntimeMemoryConfig describes the active GC/memory-limit settings.
type RuntimeMemoryConfig struct {
	GOGC           int
	MemoryLimitMB  int64
	CleanupEvery   time.Duration
	LimitFromEnv   bool
	GOGCFromEnv    bool
	AutoCleanupOff bool
}

var (
	memHooksMu     sync.Mutex
	memHooks       []func(aggressive bool)
	ramCleanupMu   sync.Mutex
	activeMemCfgMu sync.RWMutex
	activeMemCfg   = RuntimeMemoryConfig{
		GOGC:          DefaultGOGC,
		MemoryLimitMB: DefaultRAMLimitMB,
		CleanupEvery:  DefaultRAMCleanupInterval,
	}
)

// RegisterMemoryCleanupHook registers a callback invoked during automatic and
// manual RAM cleanup (e.g. SQLite PRAGMA shrink_memory, cache pruning).
func RegisterMemoryCleanupHook(fn func(aggressive bool)) {
	if fn == nil {
		return
	}
	memHooksMu.Lock()
	memHooks = append(memHooks, fn)
	memHooksMu.Unlock()
}

// ConfigureRuntimeMemory tunes Go's GC target (GOGC) and soft memory limit
// (GOMEMLIMIT) for low-RAM bot operation using config.json defaults and
// optional env var overrides.
func ConfigureRuntimeMemory() RuntimeMemoryConfig {
	cfg := RuntimeMemoryConfig{
		GOGC:          DefaultGOGC,
		MemoryLimitMB: DefaultRAMLimitMB,
		CleanupEvery:  DefaultRAMCleanupInterval,
	}
	if jsonConf, err := config.LoadConfig(); err == nil && jsonConf != nil {
		if jsonConf.Memory.GOGC >= 10 && jsonConf.Memory.GOGC <= 500 {
			cfg.GOGC = jsonConf.Memory.GOGC
		}
		if jsonConf.Memory.RAMLimitMB >= 32 {
			cfg.MemoryLimitMB = int64(jsonConf.Memory.RAMLimitMB)
		}
		if jsonConf.Memory.CleanupIntervalMin > 0 {
			cfg.CleanupEvery = time.Duration(jsonConf.Memory.CleanupIntervalMin) * time.Minute
		} else if jsonConf.Memory.CleanupIntervalMin == 0 {
			cfg.AutoCleanupOff = true
			cfg.CleanupEvery = 0
		}
	}

	if raw := strings.TrimSpace(os.Getenv("GOGC")); raw != "" {
		cfg.GOGCFromEnv = true
		if strings.EqualFold(raw, "off") {
			cfg.GOGC = -1
		} else if v, err := strconv.Atoi(raw); err == nil {
			cfg.GOGC = v
		}
	} else {
		if raw := strings.TrimSpace(os.Getenv("BOT_GOGC")); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v >= 10 && v <= 500 {
				cfg.GOGC = v
			}
		}
		debug.SetGCPercent(cfg.GOGC)
	}

	if raw := strings.TrimSpace(os.Getenv("GOMEMLIMIT")); raw != "" {
		cfg.LimitFromEnv = true
		// Read current limit back without changing it.
		if lim := debug.SetMemoryLimit(-1); lim > 0 && lim < (1<<50) {
			cfg.MemoryLimitMB = lim / (1024 * 1024)
		}
	} else {
		if raw := strings.TrimSpace(os.Getenv("BOT_RAM_LIMIT_MB")); raw != "" {
			if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
				if v <= 0 {
					cfg.MemoryLimitMB = 0
				} else {
					if v < 32 {
						v = 32
					}
					cfg.MemoryLimitMB = v
				}
			}
		}
		if cfg.MemoryLimitMB > 0 {
			debug.SetMemoryLimit(cfg.MemoryLimitMB * 1024 * 1024)
		}
	}

	if raw := strings.TrimSpace(os.Getenv("RAM_CLEANUP_INTERVAL_MIN")); raw != "" {
		if mins, err := strconv.Atoi(raw); err == nil {
			if mins <= 0 {
				cfg.AutoCleanupOff = true
				cfg.CleanupEvery = 0
			} else {
				cfg.CleanupEvery = time.Duration(mins) * time.Minute
			}
		}
	}

	activeMemCfgMu.Lock()
	activeMemCfg = cfg
	activeMemCfgMu.Unlock()
	return cfg
}

// GetRuntimeMemoryConfig returns the currently configured memory settings.
func GetRuntimeMemoryConfig() RuntimeMemoryConfig {
	activeMemCfgMu.RLock()
	defer activeMemCfgMu.RUnlock()
	return activeMemCfg
}

// ReadMemorySnapshot returns current Go heap and OS RSS memory metrics.
func ReadMemorySnapshot() MemorySnapshot {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	cacheN, cacheMedia := DefaultMessageCache.Stats()
	return MemorySnapshot{
		RSSBytes:     readProcessRSSBytes(),
		HeapAlloc:    m.HeapAlloc,
		HeapInuse:    m.HeapInuse,
		HeapIdle:     m.HeapIdle,
		HeapReleased: m.HeapReleased,
		Sys:          m.Sys,
		NumGC:        m.NumGC,
		Goroutines:   runtime.NumGoroutine(),
		MsgCacheN:    cacheN,
		MsgCacheData: cacheMedia,
	}
}

// RunRAMCleanup prunes in-memory caches, asks SQLite connections to shrink page
// caches, evicts resident embedded binary .rodata pages, runs GC, and returns
// freed heap spans to the OS immediately via debug.FreeOSMemory.
func RunRAMCleanup(aggressive bool) RAMCleanupResult {
	ramCleanupMu.Lock()
	defer ramCleanupMu.Unlock()

	start := time.Now()
	before := ReadMemorySnapshot()

	memHooksMu.Lock()
	hooks := append([]func(bool){}, memHooks...)
	memHooksMu.Unlock()

	for _, fn := range hooks {
		func() {
			defer func() { _ = recover() }()
			fn(aggressive)
		}()
	}

	DefaultMessageCache.Prune(time.Now())
	var mediaFreed int64
	if aggressive {
		mediaFreed = DefaultMessageCache.TrimMediaOlderThan(15 * time.Minute)
	} else {
		mediaFreed = DefaultMessageCache.TrimMediaOlderThan(time.Hour)
	}

	ReleaseEmbeddedBinPages()
	runtime.GC()
	debug.FreeOSMemory()

	after := ReadMemorySnapshot()
	return RAMCleanupResult{
		Before:          before,
		After:           after,
		MsgMediaFreed:   mediaFreed,
		HooksExecuted:   len(hooks),
		Aggressive:      aggressive,
		DurationElapsed: time.Since(start),
	}
}

// StartAutoRAMCleanup launches a background goroutine that periodically runs
// RunRAMCleanup (plus an initial post-boot pass after 15 seconds).
func StartAutoRAMCleanup(stop <-chan struct{}) {
	cfg := GetRuntimeMemoryConfig()
	if cfg.AutoCleanupOff || cfg.CleanupEvery <= 0 {
		return
	}

	go func() {
		// Run an initial pass shortly after boot/history sync settles.
		bootTimer := time.NewTimer(15 * time.Second)
		select {
		case <-stop:
			bootTimer.Stop()
			return
		case <-bootTimer.C:
			logRAMCleanupIfSignificant("boot", RunRAMCleanup(false))
		}

		ticker := time.NewTicker(cfg.CleanupEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				snap := ReadMemorySnapshot()
				// Switch to aggressive trim when RSS or HeapInuse exceeds the soft limit.
				aggressive := false
				if cfg.MemoryLimitMB > 0 {
					limitBytes := uint64(cfg.MemoryLimitMB) * 1024 * 1024
					if snap.RSSBytes > limitBytes || snap.HeapInuse > limitBytes {
						aggressive = true
					}
				}
				logRAMCleanupIfSignificant("auto", RunRAMCleanup(aggressive))
			}
		}
	}()
}

func logRAMCleanupIfSignificant(reason string, res RAMCleanupResult) {
	const minLogDelta = 2 * 1024 * 1024
	rssDropped := res.Before.RSSBytes > res.After.RSSBytes && (res.Before.RSSBytes-res.After.RSSBytes) >= minLogDelta
	heapDropped := res.Before.HeapInuse > res.After.HeapInuse && (res.Before.HeapInuse-res.After.HeapInuse) >= minLogDelta
	if !rssDropped && !heapDropped {
		return
	}
	if res.After.RSSBytes > 0 {
		fmt.Printf("🧹 [RAM:%s] RSS %.1f MB -> %.1f MB | HeapInuse %.1f MB -> %.1f MB (took %s)\n",
			reason,
			bytesToMB(res.Before.RSSBytes), bytesToMB(res.After.RSSBytes),
			bytesToMB(res.Before.HeapInuse), bytesToMB(res.After.HeapInuse),
			res.DurationElapsed.Round(time.Millisecond),
		)
		return
	}
	fmt.Printf("🧹 [RAM:%s] HeapInuse %.1f MB -> %.1f MB | HeapAlloc %.1f MB -> %.1f MB (took %s)\n",
		reason,
		bytesToMB(res.Before.HeapInuse), bytesToMB(res.After.HeapInuse),
		bytesToMB(res.Before.HeapAlloc), bytesToMB(res.After.HeapAlloc),
		res.DurationElapsed.Round(time.Millisecond),
	)
}

func bytesToMB(b uint64) float64 {
	return float64(b) / (1024 * 1024)
}

// FormatRAMSummary renders a compact human-readable memory breakdown.
func FormatRAMSummary(snap MemorySnapshot) string {
	cfg := GetRuntimeMemoryConfig()
	var b strings.Builder
	b.WriteString("🧠 *RAM & Memory Diagnostics*\n")
	if snap.RSSBytes > 0 {
		fmt.Fprintf(&b, "• OS Process RSS: `%.1f MB`\n", bytesToMB(snap.RSSBytes))
	}
	fmt.Fprintf(&b, "• Go Heap Alloc: `%.1f MB`\n", bytesToMB(snap.HeapAlloc))
	fmt.Fprintf(&b, "• Go Heap In-Use: `%.1f MB`\n", bytesToMB(snap.HeapInuse))
	fmt.Fprintf(&b, "• Go Heap Idle: `%.1f MB` (released `%.1f MB`)\n", bytesToMB(snap.HeapIdle), bytesToMB(snap.HeapReleased))
	fmt.Fprintf(&b, "• Go Sys Total: `%.1f MB`\n", bytesToMB(snap.Sys))
	fmt.Fprintf(&b, "• MsgCache: `%d` msgs (`%.1f MB` media)\n", snap.MsgCacheN, float64(snap.MsgCacheData)/(1024*1024))
	fmt.Fprintf(&b, "• Goroutines: `%d` • GC Cycles: `%d`\n", snap.Goroutines, snap.NumGC)
	if cfg.AutoCleanupOff {
		fmt.Fprintf(&b, "• Auto-Cleanup: `OFF` • Limit: `%d MB` • GOGC: `%d`", cfg.MemoryLimitMB, cfg.GOGC)
	} else {
		fmt.Fprintf(&b, "• Auto-Cleanup: every `%s` • Limit: `%d MB` • GOGC: `%d`", cfg.CleanupEvery, cfg.MemoryLimitMB, cfg.GOGC)
	}
	return b.String()
}
