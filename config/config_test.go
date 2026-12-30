package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resetConfigTestState(origPath string) {
	configMutex.Lock()
	configPath = origPath
	configCache = nil
	configModTime = time.Time{}
	configMutex.Unlock()
}

func TestLoadConfigDefaultsAndAutoReload(t *testing.T) {
	origPath := configPath
	configPath = filepath.Join(t.TempDir(), "config.json")
	defer resetConfigTestState(origPath)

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

	rawCreated, _ := os.ReadFile(configPath)
	for _, forbidden := range []string{"helpMenuTemplate", "availableModels", "catboxUserHash"} {
		if strings.Contains(string(rawCreated), forbidden) {
			t.Fatalf("fresh config.json should not contain %q:\n%s", forbidden, string(rawCreated))
		}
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

func TestLoadConfigCleansLegacyBloat(t *testing.T) {
	origPath := configPath
	configPath = filepath.Join(t.TempDir(), "config.json")
	defer resetConfigTestState(origPath)

	legacy := `{
  "botSettings": { "botName": "MyBot", "prefix": "/", "ownerJIDs": ["628999"] },
  "webServer": { "enabled": false, "host": "0.0.0.0", "port": "6064" },
  "apis": {
    "groqApiKey": "YOUR_GROQ_API_KEY_HERE",
    "openRouterApiKey": "sk-real-key",
    "availableModels": [{"name":"Old","id":"old"}]
  },
  "downloader": { "cookiesFile": "cookies.txt", "catboxUserHash": "unused" },
  "helpMenuTemplate": { "mainMenu": "old template", "categoryMenu": "old cat" }
}`
	if err := os.WriteFile(configPath, []byte(legacy), 0644); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	conf, err := ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if conf.Settings.BotName != "MyBot" || conf.Settings.Prefix != "/" || conf.WebServer.Port != "6064" {
		t.Fatalf("lost user settings during cleanup: %+v", conf)
	}
	if conf.APIs.GroqAPIKey != "" || conf.APIs.OpenRouterAPIKey != "sk-real-key" || conf.Downloader.CookiesFile != "cookies.txt" {
		t.Fatalf("unexpected api/downloader values after cleanup: apis=%+v dl=%+v", conf.APIs, conf.Downloader)
	}

	rewritten, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read cleaned config: %v", err)
	}
	for _, forbidden := range []string{"helpMenuTemplate", "availableModels", "catboxUserHash", "YOUR_GROQ_API_KEY_HERE"} {
		if strings.Contains(string(rewritten), forbidden) {
			t.Fatalf("expected legacy field %q to be stripped from disk:\n%s", forbidden, string(rewritten))
		}
	}
}
