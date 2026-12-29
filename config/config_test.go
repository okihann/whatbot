package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadConfigDefaultsAndAutoReload(t *testing.T) {
	origPath := configPath
	configPath = filepath.Join(t.TempDir(), "config.json")
	defer func() {
		configPath = origPath
		_, _ = ReloadConfig()
	}()

	conf, err := ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig (create): %v", err)
	}
	if conf.Settings.Prefix != "." || conf.WebServer.Port != "8080" || conf.WebServer.Enabled {
		t.Fatalf("unexpected defaults: %+v", conf)
	}
	if conf.Video.Preset != "ultrafast" || conf.Video.Threads != 1 || conf.Memory.RAMLimitMB != 96 {
		t.Fatalf("unexpected video/memory defaults: video=%+v memory=%+v", conf.Video, conf.Memory)
	}

	// Edit file on disk with a newer mtime and verify LoadConfig auto-reloads.
	updated := `{"botSettings":{"botName":"CustomBot","prefix":"!","ownerJIDs":["628111"]},"webServer":{"enabled":true,"port":"9090"},"video":{"preset":"superfast","maxHeight":720,"threads":2,"targetMaxMB":20}}`
	if err := os.WriteFile(configPath, []byte(updated), 0644); err != nil {
		t.Fatalf("write updated config: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(configPath, future, future)

	reloaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig (reload): %v", err)
	}
	if reloaded.Settings.BotName != "CustomBot" || reloaded.Settings.Prefix != "!" || !reloaded.WebServer.Enabled || reloaded.WebServer.Port != "9090" {
		t.Fatalf("expected auto-reloaded values, got %+v", reloaded)
	}
	if reloaded.Video.Preset != "superfast" || reloaded.Video.MaxHeight != 720 {
		t.Fatalf("expected updated video settings, got %+v", reloaded.Video)
	}
	// Unspecified sections still get clean defaults.
	if reloaded.Storage.MaxMediaMB != 150 || reloaded.Memory.RAMLimitMB != 96 {
		t.Fatalf("expected backfilled defaults, got storage=%+v memory=%+v", reloaded.Storage, reloaded.Memory)
	}
}
