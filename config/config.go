package config

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"
)

// BotSettings holds general settings for the bot.
type BotSettings struct {
	BotName     string   `json:"botName"`
	Prefix      string   `json:"prefix"`
	OwnerJIDs   []string `json:"ownerJIDs"`
	PairingMode string   `json:"pairingMode,omitempty"` // "auto" (default), "web", or "android"
}

// APISettings holds optional API keys (used as fallback when .env is unset).
type APISettings struct {
	GroqAPIKey       string   `json:"groqApiKey"`
	OpenRouterAPIKey string   `json:"openRouterApiKey"`
	JinaAPIKeys      []string `json:"jinaApiKeys,omitempty"`
	TavilyAPIKeys    []string `json:"tavilyApiKeys,omitempty"`
}

// WebServerSettings controls the built-in WhatsApp Web UI, Arcade, and AI API server.
type WebServerSettings struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    string `json:"port"`
}

// StorageSettings bounds disk usage for db/webmedia and db/webchat.db.
type StorageSettings struct {
	MaxMediaMB    int `json:"maxMediaMB"`
	MediaTTLDays  int `json:"mediaTTLDays"`
	MaxMessages   int `json:"maxMessages"`
	RetentionDays int `json:"retentionDays"`
}

// MemorySettings controls Go GC, soft RAM limit, and periodic OS memory release.
type MemorySettings struct {
	RAMLimitMB         int `json:"ramLimitMB"`
	GOGC               int `json:"gogc"`
	CleanupIntervalMin int `json:"cleanupIntervalMin"`
}

// VideoSettings tunes FFmpeg encoding speed/quality (optimized for low-vCPU VPS hosts).
type VideoSettings struct {
	Preset      string `json:"preset"`      // e.g. "ultrafast", "superfast", "veryfast"
	MaxHeight   int    `json:"maxHeight"`   // e.g. 480 or 720
	Threads     int    `json:"threads"`     // e.g. 1 on 0.4 vCPU containers
	TargetMaxMB int    `json:"targetMaxMB"` // target max MB when compressing for WhatsApp CDN
}

// DownloaderSettings holds optional downloader configuration.
type DownloaderSettings struct {
	CookiesFile string `json:"cookiesFile"`
}

// Config is the top-level structure for config.json.
// Environment variables (.env) override config.json values when explicitly set.
type Config struct {
	Settings   BotSettings        `json:"botSettings"`
	WebServer  WebServerSettings  `json:"webServer"`
	Storage    StorageSettings    `json:"storage"`
	Memory     MemorySettings     `json:"memory"`
	Video      VideoSettings      `json:"video"`
	APIs       APISettings        `json:"apis"`
	Downloader DownloaderSettings `json:"downloader"`
}

var (
	configPath    = "config.json"
	configCache   *Config
	configModTime time.Time
	configMutex   sync.Mutex
)

// IsPlaceholderSecret reports whether a config value is empty or an unedited
// template placeholder such as "YOUR_GROQ_API_KEY_HERE".
func IsPlaceholderSecret(s string) bool {
	v := strings.TrimSpace(s)
	if v == "" {
		return true
	}
	upper := strings.ToUpper(v)
	return strings.HasPrefix(upper, "YOUR_") && strings.HasSuffix(upper, "_HERE")
}

// defaultConfig provides clean, minimal defaults when config.json is missing.
func defaultConfig() *Config {
	return &Config{
		Settings: BotSettings{
			BotName:     "NopeBot",
			Prefix:      ".",
			OwnerJIDs:   []string{},
			PairingMode: "auto",
		},
		WebServer: WebServerSettings{
			Enabled: false,
			Host:    "0.0.0.0",
			Port:    "8080",
		},
		Storage: StorageSettings{
			MaxMediaMB:    150,
			MediaTTLDays:  7,
			MaxMessages:   20000,
			RetentionDays: 30,
		},
		Memory: MemorySettings{
			RAMLimitMB:         96,
			GOGC:               50,
			CleanupIntervalMin: 5,
		},
		Video: VideoSettings{
			Preset:      "ultrafast",
			MaxHeight:   480,
			Threads:     1,
			TargetMaxMB: 15,
		},
		APIs: APISettings{
			GroqAPIKey:       "",
			OpenRouterAPIKey: "",
		},
		Downloader: DownloaderSettings{
			CookiesFile: "",
		},
	}
}

func applyConfigDefaults(conf *Config) {
	def := defaultConfig()

	if strings.TrimSpace(conf.Settings.BotName) == "" {
		conf.Settings.BotName = def.Settings.BotName
	}
	if strings.TrimSpace(conf.Settings.Prefix) == "" {
		conf.Settings.Prefix = def.Settings.Prefix
	}
	if conf.Settings.OwnerJIDs == nil {
		conf.Settings.OwnerJIDs = []string{}
	}
	switch strings.ToLower(strings.TrimSpace(conf.Settings.PairingMode)) {
	case "web", "chrome":
		conf.Settings.PairingMode = "web"
	case "android":
		conf.Settings.PairingMode = "android"
	default:
		conf.Settings.PairingMode = "auto"
	}

	if strings.TrimSpace(conf.WebServer.Host) == "" {
		conf.WebServer.Host = def.WebServer.Host
	}
	if strings.TrimSpace(conf.WebServer.Port) == "" {
		conf.WebServer.Port = def.WebServer.Port
	}

	if conf.Storage.MaxMediaMB <= 0 {
		conf.Storage.MaxMediaMB = def.Storage.MaxMediaMB
	}
	if conf.Storage.MediaTTLDays <= 0 {
		conf.Storage.MediaTTLDays = def.Storage.MediaTTLDays
	}
	if conf.Storage.MaxMessages <= 0 {
		conf.Storage.MaxMessages = def.Storage.MaxMessages
	}
	if conf.Storage.RetentionDays <= 0 {
		conf.Storage.RetentionDays = def.Storage.RetentionDays
	}

	if conf.Memory.RAMLimitMB <= 0 {
		conf.Memory.RAMLimitMB = def.Memory.RAMLimitMB
	}
	if conf.Memory.GOGC <= 0 {
		conf.Memory.GOGC = def.Memory.GOGC
	}
	if conf.Memory.CleanupIntervalMin < 0 {
		conf.Memory.CleanupIntervalMin = 0
	} else if conf.Memory.CleanupIntervalMin == 0 && conf.Memory.RAMLimitMB == def.Memory.RAMLimitMB && conf.Memory.GOGC == def.Memory.GOGC {
		// Legacy config.json without a "memory" block gets the 5-minute default.
		conf.Memory.CleanupIntervalMin = def.Memory.CleanupIntervalMin
	}

	if strings.TrimSpace(conf.Video.Preset) == "" {
		conf.Video.Preset = def.Video.Preset
	}
	if conf.Video.MaxHeight <= 0 {
		conf.Video.MaxHeight = def.Video.MaxHeight
	}
	if conf.Video.Threads <= 0 {
		conf.Video.Threads = def.Video.Threads
	}
	if conf.Video.TargetMaxMB <= 0 {
		conf.Video.TargetMaxMB = def.Video.TargetMaxMB
	}

	if IsPlaceholderSecret(conf.APIs.GroqAPIKey) {
		conf.APIs.GroqAPIKey = ""
	}
	if IsPlaceholderSecret(conf.APIs.OpenRouterAPIKey) {
		conf.APIs.OpenRouterAPIKey = ""
	}
}

// hasLegacyConfigBloat reports whether raw config.json contains removed legacy
// keys or unedited placeholder secrets that should be pruned on load.
func hasLegacyConfigBloat(raw []byte) bool {
	s := string(raw)
	for _, needle := range []string{
		`"helpMenuTemplate"`,
		`"availableModels"`,
		`"catboxUserHash"`,
		`"YOUR_GROQ_API_KEY_HERE"`,
		`"YOUR_OPENROUTER_API_KEY_HERE"`,
	} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// LoadConfig reads config.json, creating it with defaults if missing,
// auto-cleaning legacy/placeholder fields, and reloading whenever modified.
func LoadConfig() (*Config, error) {
	configMutex.Lock()
	defer configMutex.Unlock()

	if info, err := os.Stat(configPath); err == nil {
		if configCache != nil && info.ModTime().Equal(configModTime) {
			return configCache, nil
		}
		file, readErr := os.ReadFile(configPath)
		if readErr != nil {
			return nil, readErr
		}
		var conf Config
		if err := json.Unmarshal(file, &conf); err != nil {
			return nil, err
		}
		applyConfigDefaults(&conf)
		if hasLegacyConfigBloat(file) {
			if cleaned, mErr := json.MarshalIndent(&conf, "", "  "); mErr == nil {
				if wErr := os.WriteFile(configPath, append(cleaned, '\n'), 0644); wErr == nil {
					if updatedInfo, sErr := os.Stat(configPath); sErr == nil {
						info = updatedInfo
					}
				}
			}
		}
		configCache = &conf
		configModTime = info.ModTime()
		return configCache, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	defaultConf := defaultConfig()
	data, err := json.MarshalIndent(defaultConf, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(configPath, append(data, '\n'), 0644); err != nil {
		return nil, err
	}
	if info, statErr := os.Stat(configPath); statErr == nil {
		configModTime = info.ModTime()
	}
	configCache = defaultConf
	return configCache, nil
}

// ReloadConfig clears the cache and forces a fresh read of config.json.
func ReloadConfig() (*Config, error) {
	configMutex.Lock()
	configCache = nil
	configModTime = time.Time{}
	configMutex.Unlock()
	return LoadConfig()
}

func SaveConfig(conf *Config) error {
	configMutex.Lock()
	defer configMutex.Unlock()

	applyConfigDefaults(conf)
	data, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		return err
	}
	if info, statErr := os.Stat(configPath); statErr == nil {
		configModTime = info.ModTime()
	}
	configCache = conf
	return nil
}
