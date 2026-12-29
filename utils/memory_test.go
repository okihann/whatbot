package utils

import (
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunRAMCleanupInvokesHooksAndTrimsMedia(t *testing.T) {
	var called atomic.Int32
	RegisterMemoryCleanupHook(func(aggressive bool) {
		if aggressive {
			called.Add(1)
		}
	})

	// Seed an old media cache entry to confirm aggressive trim drops its MediaData.
	oldCache := NewMessageCache()
	oldCache.Put("bot", "m1", &CachedMessage{
		MediaData: make([]byte, 4096),
		StoredAt:  time.Now().Add(-2 * time.Hour),
	})
	freed := oldCache.TrimMediaOlderThan(30 * time.Minute)
	if freed != 4096 {
		t.Fatalf("expected 4096 bytes freed, got %d", freed)
	}
	if n, mediaBytes := oldCache.Stats(); n != 1 || mediaBytes != 0 {
		t.Fatalf("expected metadata kept and mediaBytes=0, got n=%d mediaBytes=%d", n, mediaBytes)
	}

	res := RunRAMCleanup(true)
	if called.Load() == 0 {
		t.Fatal("expected registered memory cleanup hook to execute")
	}
	if res.After.HeapAlloc == 0 {
		t.Fatal("expected non-zero HeapAlloc in snapshot")
	}
	summary := FormatRAMSummary(res.After)
	if !strings.Contains(summary, "Go Heap Alloc") {
		t.Fatalf("unexpected RAM summary:\n%s", summary)
	}
}

func TestConfigureRuntimeMemoryEnvOverrides(t *testing.T) {
	origLimit := debug.SetMemoryLimit(-1)
	origGOGC := debug.SetGCPercent(-1)
	debug.SetGCPercent(origGOGC)
	defer func() {
		debug.SetMemoryLimit(origLimit)
		debug.SetGCPercent(origGOGC)
	}()

	t.Setenv("GOGC", "")
	t.Setenv("GOMEMLIMIT", "")
	t.Setenv("BOT_GOGC", "40")
	t.Setenv("BOT_RAM_LIMIT_MB", "80")
	t.Setenv("RAM_CLEANUP_INTERVAL_MIN", "3")

	cfg := ConfigureRuntimeMemory()
	if cfg.GOGC != 40 {
		t.Fatalf("expected GOGC=40, got %d", cfg.GOGC)
	}
	if cfg.MemoryLimitMB != 80 {
		t.Fatalf("expected MemoryLimitMB=80, got %d", cfg.MemoryLimitMB)
	}
	if cfg.CleanupEvery != 3*time.Minute {
		t.Fatalf("expected CleanupEvery=3m, got %s", cfg.CleanupEvery)
	}
}
