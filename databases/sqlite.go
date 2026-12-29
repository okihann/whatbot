package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// OpenSequentialSQLite opens a modernc.org/sqlite database tuned for fast
// sequential reads and writes:
//   - Single pooled connection (MaxOpenConns=1) eliminates SQLITE_BUSY write
//     contention across goroutines.
//   - WAL journal mode + synchronous=NORMAL turns writes into fast sequential
//     appends instead of full rollback-journal fsyncs.
//   - 4 MB RAM page cache and disabled mmap keep idle RAM low across multiple
//     SQLite databases while WAL keeps sequential queries fast.
func OpenSequentialSQLite(dbPath string) (*sql.DB, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("create sqlite dir: %w", err)
		}
	}

	dsn := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_pragma=cache_size(-4000)&_pragma=temp_store(DEFAULT)&_pragma=mmap_size(0)&_pragma=wal_autocheckpoint(1000)",
		dbPath,
	)

	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}

	// Strictly sequential single connection: no lock contention, predictable I/O.
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)

	// Explicitly verify and enforce pragmas on the active connection.
	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=10000;",
		"PRAGMA cache_size=-4000;",
		"PRAGMA temp_store=DEFAULT;",
		"PRAGMA mmap_size=0;",
		"PRAGMA wal_autocheckpoint=1000;",
	}
	for _, p := range pragmas {
		if _, err := conn.Exec(p); err != nil {
			conn.Close()
			return nil, fmt.Errorf("apply %s: %w", p, err)
		}
	}

	return conn, nil
}

// ShrinkMemory asks SQLite to release as much cached page memory as possible.
func ShrinkMemory(conn *sql.DB) {
	if conn == nil {
		return
	}
	_, _ = conn.Exec("PRAGMA shrink_memory;")
}

// CheckpointWAL truncates the SQLite WAL file back into the main database so
// long-running bots do not accumulate multi-hundred-MB .db-wal files.
func CheckpointWAL(conn *sql.DB) {
	if conn == nil {
		return
	}
	_, _ = conn.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
}

// ReclaimSpace frees unused SQLite pages back to the OS. Databases in
// INCREMENTAL auto_vacuum mode run a fast incremental_vacuum; legacy databases
// with substantial wasted space (>= 4 MB or >= 25% free and >= 2 MB) are
// migrated once to auto_vacuum=INCREMENTAL via VACUUM.
func ReclaimSpace(conn *sql.DB) {
	if conn == nil {
		return
	}
	var autoVac, pageCount, freeCount, pageSize int64
	_ = conn.QueryRow("PRAGMA auto_vacuum;").Scan(&autoVac)
	_ = conn.QueryRow("PRAGMA page_count;").Scan(&pageCount)
	_ = conn.QueryRow("PRAGMA freelist_count;").Scan(&freeCount)
	_ = conn.QueryRow("PRAGMA page_size;").Scan(&pageSize)

	if pageSize <= 0 {
		pageSize = 4096
	}
	freeBytes := freeCount * pageSize
	totalBytes := pageCount * pageSize

	if autoVac == 2 {
		if freeCount > 0 {
			_, _ = conn.Exec("PRAGMA incremental_vacuum;")
		}
		CheckpointWAL(conn)
		return
	}

	// Upgrade legacy DBs to INCREMENTAL auto_vacuum when reclaiming meaningful space.
	if freeBytes >= 4*1024*1024 || (totalBytes >= 2*1024*1024 && pageCount > 0 && freeCount*4 >= pageCount) {
		_, _ = conn.Exec("PRAGMA auto_vacuum=INCREMENTAL;")
		_, _ = conn.Exec("VACUUM;")
		CheckpointWAL(conn)
		return
	}
	CheckpointWAL(conn)
}

// CheckpointAndClose flushes the WAL into the main database file and closes it.
func CheckpointAndClose(conn *sql.DB) error {
	if conn == nil {
		return nil
	}
	_, _ = conn.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return conn.Close()
}

// SQLiteStatus reads active PRAGMA settings for diagnostics/status endpoints.
func SQLiteStatus(conn *sql.DB) map[string]string {
	status := map[string]string{}
	if conn == nil {
		return status
	}
	for _, name := range []string{"journal_mode", "synchronous", "foreign_keys", "busy_timeout", "cache_size"} {
		var val string
		if err := conn.QueryRow("PRAGMA " + name + ";").Scan(&val); err == nil {
			status[name] = strings.ToLower(val)
		}
	}
	return status
}
