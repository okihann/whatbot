package db

import (
	"bot/config"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultWebMediaMaxMB        = 150
	DefaultWebMediaTTLDays      = 7
	DefaultWebAvatarTTLHours    = 24
	DefaultWebChatMaxMessages   = 20000
	DefaultWebChatRetentionDays = 30
	DefaultMediaProtoTTLDays    = 7
)

// StoragePolicy bounds disk growth for db/webmedia and db/webchat.db.
type StoragePolicy struct {
	MaxMediaBytes    int64
	MediaTTL         time.Duration
	AvatarTTL        time.Duration
	MaxMessages      int
	MessageRetention time.Duration
	MediaProtoTTL    time.Duration
}

// DefaultStoragePolicyFromEnv returns the active storage policy, reading
// optional environment overrides:
//   - WEB_MEDIA_MAX_MB (default 150)
//   - WEB_MEDIA_TTL_DAYS (default 7)
//   - WEB_CHAT_MAX_MESSAGES (default 20000)
//   - WEB_CHAT_RETENTION_DAYS (default 30)
func DefaultStoragePolicyFromEnv() StoragePolicy {
	baseMaxMB := DefaultWebMediaMaxMB
	baseMediaTTL := DefaultWebMediaTTLDays
	baseMaxMsgs := DefaultWebChatMaxMessages
	baseRetDays := DefaultWebChatRetentionDays

	if conf, err := config.LoadConfig(); err == nil && conf != nil {
		if conf.Storage.MaxMediaMB > 0 {
			baseMaxMB = conf.Storage.MaxMediaMB
		}
		if conf.Storage.MediaTTLDays > 0 {
			baseMediaTTL = conf.Storage.MediaTTLDays
		}
		if conf.Storage.MaxMessages > 0 {
			baseMaxMsgs = conf.Storage.MaxMessages
		}
		if conf.Storage.RetentionDays > 0 {
			baseRetDays = conf.Storage.RetentionDays
		}
	}

	maxMB := envIntPositive("WEB_MEDIA_MAX_MB", baseMaxMB)
	mediaTTLDays := envIntPositive("WEB_MEDIA_TTL_DAYS", baseMediaTTL)
	maxMsgs := envIntPositive("WEB_CHAT_MAX_MESSAGES", baseMaxMsgs)
	retDays := envIntPositive("WEB_CHAT_RETENTION_DAYS", baseRetDays)

	return StoragePolicy{
		MaxMediaBytes:    int64(maxMB) * 1024 * 1024,
		MediaTTL:         time.Duration(mediaTTLDays) * 24 * time.Hour,
		AvatarTTL:        DefaultWebAvatarTTLHours * time.Hour,
		MaxMessages:      maxMsgs,
		MessageRetention: time.Duration(retDays) * 24 * time.Hour,
		MediaProtoTTL:    DefaultMediaProtoTTLDays * 24 * time.Hour,
	}
}

func envIntPositive(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

// StoragePruneResult summarizes space reclaimed by a prune or purge pass.
type StoragePruneResult struct {
	FilesRemoved        int
	BytesFreed          int64
	MessagesDeleted     int64
	MediaProtosCleared  int64
	RemainingMediaBytes int64
	TempFilesRemoved    int
	TempBytesFreed      int64
}

// runRaw executes fn directly on the single SQLite connection inside the
// sequential writeLoop goroutine after flushing any buffered transaction batch.
func (cs *ChatStore) runRaw(fn func(conn *sql.DB)) {
	if cs == nil || cs.closed.Load() || fn == nil {
		return
	}
	done := make(chan struct{})
	select {
	case cs.writes <- writeOp{rawFn: fn, done: done}:
		<-done
	case <-cs.stopCh:
	}
}

// Checkpoint truncates the webchat WAL file back into webchat.db.
func (cs *ChatStore) Checkpoint() {
	if cs == nil {
		return
	}
	cs.runRaw(func(conn *sql.DB) {
		CheckpointWAL(conn)
	})
}

// ShrinkMemory releases cached SQLite page memory for webchat.db.
func (cs *ChatStore) ShrinkMemory() {
	if cs == nil {
		return
	}
	cs.runRaw(func(conn *sql.DB) {
		ShrinkMemory(conn)
	})
}

type mediaFileEntry struct {
	fullPath string
	relPath  string
	size     int64
	modTime  time.Time
	isAvatar bool
}

// PruneStorage enforces TTL and disk-budget limits on db/webmedia and
// retention/row caps on db/webchat.db, then reclaims unused SQLite pages.
func (cs *ChatStore) PruneStorage(policy StoragePolicy) StoragePruneResult {
	var res StoragePruneResult
	if cs == nil || cs.closed.Load() {
		return res
	}

	now := time.Now()
	deletedRels := make([]string, 0)

	// 1. Scan db/webmedia and evict expired files + oldest files over byte quota.
	var files []mediaFileEntry
	var totalBytes int64
	if cs.mediaRoot != "" {
		_ = filepath.WalkDir(cs.mediaRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil || !info.Mode().IsRegular() {
				return nil
			}
			rel, relErr := filepath.Rel(cs.mediaRoot, path)
			if relErr != nil {
				return nil
			}
			slashRel := filepath.ToSlash(rel)
			isAvatar := slashRel == "avatars" || strings.HasPrefix(slashRel, "avatars/")
			files = append(files, mediaFileEntry{
				fullPath: path,
				relPath:  rel,
				size:     info.Size(),
				modTime:  info.ModTime(),
				isAvatar: isAvatar,
			})
			totalBytes += info.Size()
			return nil
		})
	}

	kept := make([]mediaFileEntry, 0, len(files))
	for _, f := range files {
		age := now.Sub(f.modTime)
		expired := false
		if f.isAvatar && policy.AvatarTTL > 0 && age > policy.AvatarTTL {
			expired = true
		} else if !f.isAvatar && policy.MediaTTL > 0 && age > policy.MediaTTL {
			expired = true
		}
		if expired {
			if rmErr := os.Remove(f.fullPath); rmErr == nil || os.IsNotExist(rmErr) {
				res.FilesRemoved++
				res.BytesFreed += f.size
				totalBytes -= f.size
				if !f.isAvatar {
					deletedRels = append(deletedRels, f.relPath)
				}
				continue
			}
		}
		kept = append(kept, f)
	}

	// Enforce hard disk budget by deleting oldest files first.
	if policy.MaxMediaBytes > 0 && totalBytes > policy.MaxMediaBytes {
		sort.Slice(kept, func(i, j int) bool {
			return kept[i].modTime.Before(kept[j].modTime)
		})
		for _, f := range kept {
			if totalBytes <= policy.MaxMediaBytes {
				break
			}
			if rmErr := os.Remove(f.fullPath); rmErr == nil || os.IsNotExist(rmErr) {
				res.FilesRemoved++
				res.BytesFreed += f.size
				totalBytes -= f.size
				if !f.isAvatar {
					deletedRels = append(deletedRels, f.relPath)
				}
			}
		}
	}

	if totalBytes < 0 {
		totalBytes = 0
	}
	res.RemainingMediaBytes = totalBytes

	// 2. Prune SQLite rows, clear old media_proto blobs, and clear evicted file references.
	var orphanedMedia []string
	cs.runRaw(func(conn *sql.DB) {
		tx, err := conn.Begin()
		if err == nil {
			// Clear DB pointers to files evicted from db/webmedia so on-demand download can re-fetch if needed.
			for _, rel := range deletedRels {
				slash := filepath.ToSlash(rel)
				_, _ = tx.Exec(`
					UPDATE messages
					SET media_path = CASE WHEN media_path = ? OR media_path = ? THEN '' ELSE media_path END,
					    audio_path = CASE WHEN audio_path = ? OR audio_path = ? THEN '' ELSE audio_path END,
					    thumb_path = CASE WHEN thumb_path = ? OR thumb_path = ? THEN '' ELSE thumb_path END
					WHERE media_path IN (?, ?) OR audio_path IN (?, ?) OR thumb_path IN (?, ?)
				`, rel, slash, rel, slash, rel, slash, rel, slash, rel, slash, rel, slash)
			}

			// Clear stale media_proto BLOBs (CDN keys expire anyway).
			if policy.MediaProtoTTL > 0 {
				protoCutoff := now.Add(-policy.MediaProtoTTL).Unix()
				if r, execErr := tx.Exec(`
					UPDATE messages
					SET media_proto = NULL
					WHERE media_proto IS NOT NULL
					  AND timestamp > 0 AND timestamp < ?
				`, protoCutoff); execErr == nil {
					if n, _ := r.RowsAffected(); n > 0 {
						res.MediaProtosCleared += n
					}
				}
			}

			// Collect disk media paths of rows about to be deleted by retention age.
			if policy.MessageRetention > 0 {
				msgCutoff := now.Add(-policy.MessageRetention).Unix()
				orphanedMedia = append(orphanedMedia, collectMediaPaths(tx, `
					SELECT media_path, audio_path, thumb_path FROM messages
					WHERE timestamp > 0 AND timestamp < ?
				`, msgCutoff)...)
				if r, execErr := tx.Exec(`DELETE FROM messages WHERE timestamp > 0 AND timestamp < ?`, msgCutoff); execErr == nil {
					if n, _ := r.RowsAffected(); n > 0 {
						res.MessagesDeleted += n
					}
				}
			}

			// Enforce hard max total message count.
			if policy.MaxMessages > 0 {
				orphanedMedia = append(orphanedMedia, collectMediaPaths(tx, `
					SELECT media_path, audio_path, thumb_path FROM messages
					WHERE rowid IN (
						SELECT rowid FROM messages ORDER BY timestamp DESC LIMIT -1 OFFSET ?
					)
				`, policy.MaxMessages)...)
				if r, execErr := tx.Exec(`
					DELETE FROM messages
					WHERE rowid IN (
						SELECT rowid FROM messages ORDER BY timestamp DESC LIMIT -1 OFFSET ?
					)
				`, policy.MaxMessages); execErr == nil {
					if n, _ := r.RowsAffected(); n > 0 {
						res.MessagesDeleted += n
					}
				}
			}

			_ = tx.Commit()
		}

		ReclaimSpace(conn)
	})

	// Delete any media files referenced solely by just-pruned message rows.
	if cs.mediaRoot != "" && len(orphanedMedia) > 0 {
		for _, rel := range orphanedMedia {
			full := filepath.Join(cs.mediaRoot, filepath.FromSlash(rel))
			if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() {
				if os.Remove(full) == nil {
					res.FilesRemoved++
					res.BytesFreed += info.Size()
					if res.RemainingMediaBytes >= info.Size() {
						res.RemainingMediaBytes -= info.Size()
					}
				}
			}
		}
	}

	removeEmptySubdirs(cs.mediaRoot)
	return res
}

// PurgeWebMedia aggressively removes all cached files under db/webmedia,
// clears media paths and media_proto blobs in webchat.db, and compacts the DB.
// WhatsApp session credentials (session.db) and bot settings (botdata.db) are untouched.
func (cs *ChatStore) PurgeWebMedia() StoragePruneResult {
	var res StoragePruneResult
	if cs == nil || cs.closed.Load() {
		return res
	}

	if cs.mediaRoot != "" {
		_ = filepath.WalkDir(cs.mediaRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil || !info.Mode().IsRegular() {
				return nil
			}
			if os.Remove(path) == nil {
				res.FilesRemoved++
				res.BytesFreed += info.Size()
			}
			return nil
		})
		removeEmptySubdirs(cs.mediaRoot)
	}

	cs.runRaw(func(conn *sql.DB) {
		if r, err := conn.Exec(`
			UPDATE messages
			SET media_path = '', audio_path = '', thumb_path = '', media_proto = NULL
			WHERE media_path != '' OR audio_path != '' OR thumb_path != '' OR media_proto IS NOT NULL
		`); err == nil {
			if n, _ := r.RowsAffected(); n > 0 {
				res.MediaProtosCleared = n
			}
		}
		_, _ = conn.Exec(`PRAGMA auto_vacuum=INCREMENTAL;`)
		_, _ = conn.Exec(`VACUUM;`)
		CheckpointWAL(conn)
	})

	return res
}

// DeleteAccountData removes all chats, messages, contacts, and cached media
// files belonging to an unlinked WhatsApp account so removed accounts don't
// leave orphaned disk usage behind.
func (cs *ChatStore) DeleteAccountData(accountID string) {
	if cs == nil || cs.closed.Load() {
		return
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return
	}

	cs.runRaw(func(conn *sql.DB) {
		tx, err := conn.Begin()
		if err == nil {
			_, _ = tx.Exec(`DELETE FROM messages WHERE account_id = ?`, accountID)
			_, _ = tx.Exec(`DELETE FROM chats WHERE account_id = ?`, accountID)
			_, _ = tx.Exec(`DELETE FROM contacts WHERE account_id = ?`, accountID)
			_ = tx.Commit()
		}
		ReclaimSpace(conn)
	})

	if cs.mediaRoot != "" {
		safeAcct := sanitizePathSegment(accountID)
		_ = os.RemoveAll(filepath.Join(cs.mediaRoot, safeAcct))
		_ = os.RemoveAll(filepath.Join(cs.mediaRoot, "avatars", safeAcct))
	}
}

func collectMediaPaths(tx *sql.Tx, query string, args ...any) []string {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var mp, ap, tp string
		if rows.Scan(&mp, &ap, &tp) == nil {
			if mp != "" {
				out = append(out, mp)
			}
			if ap != "" {
				out = append(out, ap)
			}
			if tp != "" {
				out = append(out, tp)
			}
		}
	}
	return out
}

func removeEmptySubdirs(root string) {
	if root == "" {
		return
	}
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	// Walk bottom-up (longest paths first).
	sort.Slice(dirs, func(i, j int) bool {
		return len(dirs[i]) > len(dirs[j])
	})
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err == nil && len(entries) == 0 {
			_ = os.Remove(d)
		}
	}
}

// SweepStaleTempFiles cleans up abandoned temporary files from crashes or
// interrupted commands in ./temp, ./bin_cache, and os.TempDir().
func SweepStaleTempFiles(maxAge time.Duration) (removed int, bytesFreed int64) {
	cutoff := time.Now().Add(-maxAge)

	// 1. Clean ./temp directory entries older than maxAge.
	if entries, err := os.ReadDir("temp"); err == nil {
		for _, e := range entries {
			full := filepath.Join("temp", e.Name())
			info, statErr := e.Info()
			if statErr != nil || info.ModTime().After(cutoff) {
				continue
			}
			sz := pathSize(full)
			if os.RemoveAll(full) == nil {
				removed++
				bytesFreed += sz
			}
		}
	}

	// 2. Clean orphaned extraction temp files / audio scratch dirs inside bin_cache.
	if entries, err := os.ReadDir("bin_cache"); err == nil {
		for _, e := range entries {
			name := e.Name()
			if !strings.Contains(name, ".tmp-") && !strings.HasPrefix(name, "wa-audio-") {
				continue
			}
			full := filepath.Join("bin_cache", name)
			info, statErr := e.Info()
			if statErr != nil || info.ModTime().After(cutoff) {
				continue
			}
			sz := pathSize(full)
			if os.RemoveAll(full) == nil {
				removed++
				bytesFreed += sz
			}
		}
	}

	// 3. Clean stale nopebot-* dirs in OS temp dir.
	if entries, err := os.ReadDir(os.TempDir()); err == nil {
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "nopebot-") {
				continue
			}
			full := filepath.Join(os.TempDir(), e.Name())
			info, statErr := e.Info()
			if statErr != nil || info.ModTime().After(cutoff) {
				continue
			}
			sz := pathSize(full)
			if os.RemoveAll(full) == nil {
				removed++
				bytesFreed += sz
			}
		}
	}

	return removed, bytesFreed
}

// StorageUsage holds a human-friendly disk usage breakdown for the bot workspace.
type StorageUsage struct {
	WebMediaBytes      int64
	WebMediaFiles      int
	WebChatDBBytes     int64
	SessionDBBytes     int64
	BotDataDBBytes     int64
	ConversationsBytes int64
	BinCacheBytes      int64
	TempBytes          int64
	WorkspaceBytes     int64
	TotalBytes         int64
}

// MeasureStorage computes current disk usage across the bot's runtime directories and DBs.
func MeasureStorage(dbDir string) StorageUsage {
	if dbDir == "" {
		dbDir = "db"
	}
	var u StorageUsage
	u.WebMediaBytes, u.WebMediaFiles = dirSizeAndCount(filepath.Join(dbDir, "webmedia"))
	u.WebChatDBBytes = sqliteFilesSize(filepath.Join(dbDir, "webchat.db"))
	u.SessionDBBytes = sqliteFilesSize(filepath.Join(dbDir, "session.db"))
	u.BotDataDBBytes = sqliteFilesSize(filepath.Join(dbDir, "botdata.db"))
	u.ConversationsBytes, _ = dirSizeAndCount(filepath.Join(dbDir, "conversations"))
	u.BinCacheBytes, _ = dirSizeAndCount("bin_cache")
	u.TempBytes, _ = dirSizeAndCount("temp")
	u.WorkspaceBytes, _ = dirSizeAndCount("workspace")
	u.TotalBytes = u.WebMediaBytes + u.WebChatDBBytes + u.SessionDBBytes + u.BotDataDBBytes +
		u.ConversationsBytes + u.BinCacheBytes + u.TempBytes + u.WorkspaceBytes
	return u
}

func sqliteFilesSize(base string) int64 {
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, err := os.Stat(base + suffix); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

func dirSizeAndCount(root string) (int64, int) {
	var total int64
	var count int
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, statErr := d.Info(); statErr == nil && info.Mode().IsRegular() {
			total += info.Size()
			count++
		}
		return nil
	})
	return total, count
}

func pathSize(p string) int64 {
	info, err := os.Stat(p)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	sz, _ := dirSizeAndCount(p)
	return sz
}

// FormatBytes formats a byte count into a concise human-readable string (e.g. "12.4 MB").
func FormatBytes(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.2f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
