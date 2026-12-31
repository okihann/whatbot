package db

import (
	"database/sql"
	"strings"
	"time"
)

// ConfessionRecord stores an anonymous two-way confession thread.
type ConfessionRecord struct {
	ID            string `json:"id"`
	SenderJID     string `json:"senderJid"`
	TargetJID     string `json:"targetJid"`
	Alias         string `json:"alias"`
	Message       string `json:"message"`
	Status        string `json:"status"` // open, closed
	LastTargetMsg string `json:"lastTargetMsg"`
	LastSenderMsg string `json:"lastSenderMsg"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

func initExtraSchema(conn *sql.DB) error {
	extra := `
	CREATE TABLE IF NOT EXISTS rpg_players (
		player_id  TEXT PRIMARY KEY,
		name       TEXT NOT NULL DEFAULT '',
		level      INTEGER NOT NULL DEFAULT 1,
		net_worth  INTEGER NOT NULL DEFAULT 0,
		power      INTEGER NOT NULL DEFAULT 0,
		data_json  TEXT NOT NULL,
		updated_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_rpg_networth ON rpg_players (net_worth DESC);
	CREATE INDEX IF NOT EXISTS idx_rpg_level ON rpg_players (level DESC);
	CREATE INDEX IF NOT EXISTS idx_rpg_power ON rpg_players (power DESC);

	CREATE TABLE IF NOT EXISTS rpg_guilds (
		guild_id   TEXT PRIMARY KEY,
		name       TEXT NOT NULL UNIQUE,
		leader_id  TEXT NOT NULL,
		level      INTEGER NOT NULL DEFAULT 1,
		treasury   INTEGER NOT NULL DEFAULT 0,
		data_json  TEXT NOT NULL,
		created_at INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS confessions (
		id              TEXT PRIMARY KEY,
		sender_jid      TEXT NOT NULL,
		target_jid      TEXT NOT NULL,
		alias           TEXT NOT NULL DEFAULT '',
		message         TEXT NOT NULL DEFAULT '',
		status          TEXT NOT NULL DEFAULT 'open',
		last_target_msg TEXT NOT NULL DEFAULT '',
		last_sender_msg TEXT NOT NULL DEFAULT '',
		created_at      INTEGER NOT NULL DEFAULT 0,
		updated_at      INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_confess_target ON confessions (target_jid, updated_at DESC);
	CREATE INDEX IF NOT EXISTS idx_confess_sender ON confessions (sender_jid, updated_at DESC);

	CREATE TABLE IF NOT EXISTS confess_blocks (
		blocker_jid TEXT NOT NULL,
		blocked_jid TEXT NOT NULL,
		created_at  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (blocker_jid, blocked_jid)
	);

	CREATE TABLE IF NOT EXISTS tenant_group_states (
		account_id         TEXT NOT NULL,
		group_jid          TEXT NOT NULL,
		banned             INTEGER NOT NULL DEFAULT 0,
		explicitly_enabled INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (account_id, group_jid)
	);
	CREATE INDEX IF NOT EXISTS idx_tgs_account ON tenant_group_states (account_id);

	CREATE TABLE IF NOT EXISTS custom_commands (
		name          TEXT PRIMARY KEY,
		kind          TEXT NOT NULL DEFAULT 'text',
		category      TEXT NOT NULL DEFAULT 'general',
		description   TEXT NOT NULL DEFAULT '',
		body          TEXT NOT NULL DEFAULT '',
		api_url       TEXT NOT NULL DEFAULT '',
		api_json_path TEXT NOT NULL DEFAULT '',
		media_path    TEXT NOT NULL DEFAULT '',
		media_mime    TEXT NOT NULL DEFAULT '',
		media_type    TEXT NOT NULL DEFAULT '',
		owner_only    INTEGER NOT NULL DEFAULT 0,
		group_only    INTEGER NOT NULL DEFAULT 0,
		admin_only    INTEGER NOT NULL DEFAULT 0,
		created_by    TEXT NOT NULL DEFAULT '',
		updated_at    INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS custom_cmd_kv (
		cmd_name TEXT NOT NULL,
		key      TEXT NOT NULL,
		val      TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (cmd_name, key)
	);
	`
	if _, err := conn.Exec(extra); err != nil {
		return err
	}

	// Safe idempotent column migrations for existing db/botdata.db files.
	migrations := []string{
		`ALTER TABLE bot_tenants ADD COLUMN jadibot_locked INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE bot_tenants ADD COLUMN groups_disabled INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN lang TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN confess_opt_out INTEGER NOT NULL DEFAULT 0`,
	}
	for _, stmt := range migrations {
		_, _ = conn.Exec(stmt) // ignore duplicate-column errors
	}
	return nil
}

// --- RPG Player & Guild Persistence ---

func (s *BotStore) SaveRPGPlayerJSON(playerID, name string, level int, netWorth, power int64, rawJSON string) error {
	if s == nil || playerID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO rpg_players (player_id, name, level, net_worth, power, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(player_id) DO UPDATE SET
			name = excluded.name,
			level = excluded.level,
			net_worth = excluded.net_worth,
			power = excluded.power,
			data_json = excluded.data_json,
			updated_at = excluded.updated_at
	`, playerID, name, level, netWorth, power, rawJSON, time.Now().Unix())
	return err
}

func (s *BotStore) GetRPGPlayerJSON(playerID string) (string, bool, error) {
	if s == nil || playerID == "" {
		return "", false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw string
	err := s.db.QueryRow(`SELECT data_json FROM rpg_players WHERE player_id = ?`, playerID).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

func (s *BotStore) ListRPGPlayersJSON(orderBy string, limit int) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	col := "net_worth"
	switch strings.ToLower(orderBy) {
	case "level", "lvl":
		col = "level"
	case "power", "atk", "combat":
		col = "power"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT data_json FROM rpg_players ORDER BY `+col+` DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			out = append(out, raw)
		}
	}
	return out, nil
}

func (s *BotStore) SaveRPGGuildJSON(guildID, name, leaderID string, level int, treasury int64, rawJSON string) error {
	if s == nil || guildID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO rpg_guilds (guild_id, name, leader_id, level, treasury, data_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(guild_id) DO UPDATE SET
			name = excluded.name,
			leader_id = excluded.leader_id,
			level = excluded.level,
			treasury = excluded.treasury,
			data_json = excluded.data_json
	`, guildID, name, leaderID, level, treasury, rawJSON, time.Now().Unix())
	return err
}

func (s *BotStore) GetRPGGuildByNameJSON(name string) (string, bool, error) {
	if s == nil || name == "" {
		return "", false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw string
	err := s.db.QueryRow(`SELECT data_json FROM rpg_guilds WHERE LOWER(name) = LOWER(?)`, strings.TrimSpace(name)).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

func (s *BotStore) GetRPGGuildByIDJSON(id string) (string, bool, error) {
	if s == nil || id == "" {
		return "", false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw string
	err := s.db.QueryRow(`SELECT data_json FROM rpg_guilds WHERE guild_id = ?`, id).Scan(&raw)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return raw, true, nil
}

func (s *BotStore) ListRPGGuildsJSON(limit int) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 15
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT data_json FROM rpg_guilds ORDER BY treasury DESC, level DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			out = append(out, raw)
		}
	}
	return out, nil
}

// --- Anonymous Confess / Menfess Persistence ---

func (s *BotStore) SaveConfession(rec *ConfessionRecord) error {
	if s == nil || rec == nil || rec.ID == "" {
		return nil
	}
	now := time.Now().Unix()
	if rec.CreatedAt == 0 {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	if rec.Status == "" {
		rec.Status = "open"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO confessions (id, sender_jid, target_jid, alias, message, status, last_target_msg, last_sender_msg, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			status = excluded.status,
			last_target_msg = excluded.last_target_msg,
			last_sender_msg = excluded.last_sender_msg,
			updated_at = excluded.updated_at
	`, rec.ID, rec.SenderJID, rec.TargetJID, rec.Alias, rec.Message, rec.Status, rec.LastTargetMsg, rec.LastSenderMsg, rec.CreatedAt, rec.UpdatedAt)
	return err
}

func (s *BotStore) GetConfession(id string) (*ConfessionRecord, error) {
	if s == nil || id == "" {
		return nil, nil
	}
	id = strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(id), "#"))
	s.mu.Lock()
	defer s.mu.Unlock()
	var r ConfessionRecord
	err := s.db.QueryRow(`SELECT id, sender_jid, target_jid, alias, message, status, last_target_msg, last_sender_msg, created_at, updated_at FROM confessions WHERE id = ?`, id).
		Scan(&r.ID, &r.SenderJID, &r.TargetJID, &r.Alias, &r.Message, &r.Status, &r.LastTargetMsg, &r.LastSenderMsg, &r.CreatedAt, &r.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *BotStore) GetConfessionByMsgID(stanzaID string) (*ConfessionRecord, error) {
	if s == nil || stanzaID == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var r ConfessionRecord
	err := s.db.QueryRow(`SELECT id, sender_jid, target_jid, alias, message, status, last_target_msg, last_sender_msg, created_at, updated_at FROM confessions WHERE last_target_msg = ? OR last_sender_msg = ? LIMIT 1`, stanzaID, stanzaID).
		Scan(&r.ID, &r.SenderJID, &r.TargetJID, &r.Alias, &r.Message, &r.Status, &r.LastTargetMsg, &r.LastSenderMsg, &r.CreatedAt, &r.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *BotStore) ListUserConfessions(userNum string, limit int) ([]ConfessionRecord, error) {
	if s == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, sender_jid, target_jid, alias, message, status, last_target_msg, last_sender_msg, created_at, updated_at FROM confessions WHERE target_jid = ? OR sender_jid = ? ORDER BY updated_at DESC LIMIT ?`, userNum, userNum, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConfessionRecord
	for rows.Next() {
		var r ConfessionRecord
		if rows.Scan(&r.ID, &r.SenderJID, &r.TargetJID, &r.Alias, &r.Message, &r.Status, &r.LastTargetMsg, &r.LastSenderMsg, &r.CreatedAt, &r.UpdatedAt) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *BotStore) BlockConfessSender(blocker, blocked string) error {
	if s == nil || blocker == "" || blocked == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT OR IGNORE INTO confess_blocks (blocker_jid, blocked_jid, created_at) VALUES (?, ?, ?)`, blocker, blocked, time.Now().Unix())
	return err
}

func (s *BotStore) IsConfessBlocked(blocker, sender string) bool {
	if s == nil || blocker == "" || sender == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM confess_blocks WHERE blocker_jid = ? AND blocked_jid = ?`, blocker, sender).Scan(&count)
	return count > 0
}

// --- Per-Account Group Enable/Disable State ---

// TenantGroupState isolates group ban/enable overrides per linked bot account
// so multiple linked bots in the same group never unlock or count each other's groups.
type TenantGroupState struct {
	AccountID         string
	GroupJID          string
	Banned            bool
	ExplicitlyEnabled bool
}

func (s *BotStore) GetTenantGroupState(accountID, groupJID string) (*TenantGroupState, bool, error) {
	if s == nil || accountID == "" || groupJID == "" {
		return nil, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var banned, explicit int
	err := s.db.QueryRow(`SELECT banned, explicitly_enabled FROM tenant_group_states WHERE account_id = ? AND group_jid = ?`, accountID, groupJID).Scan(&banned, &explicit)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &TenantGroupState{
		AccountID:         accountID,
		GroupJID:          groupJID,
		Banned:            banned != 0,
		ExplicitlyEnabled: explicit != 0,
	}, true, nil
}

func (s *BotStore) SaveTenantGroupState(st *TenantGroupState) error {
	if s == nil || st == nil || st.AccountID == "" || st.GroupJID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO tenant_group_states (account_id, group_jid, banned, explicitly_enabled)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(account_id, group_jid) DO UPDATE SET
			banned = excluded.banned,
			explicitly_enabled = excluded.explicitly_enabled
	`, st.AccountID, st.GroupJID, boolInt(st.Banned), boolInt(st.ExplicitlyEnabled))
	return err
}

func (s *BotStore) ListTenantGroupStates(accountID string) ([]*TenantGroupState, error) {
	if s == nil || accountID == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT group_jid, banned, explicitly_enabled FROM tenant_group_states WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TenantGroupState
	for rows.Next() {
		var gid string
		var banned, explicit int
		if rows.Scan(&gid, &banned, &explicit) == nil {
			out = append(out, &TenantGroupState{
				AccountID:         accountID,
				GroupJID:          gid,
				Banned:            banned != 0,
				ExplicitlyEnabled: explicit != 0,
			})
		}
	}
	return out, nil
}

func (s *BotStore) ClearTenantGroupStates(accountID string, banned, explicit bool) error {
	if s == nil || accountID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE tenant_group_states SET banned = ?, explicitly_enabled = ? WHERE account_id = ?`, boolInt(banned), boolInt(explicit), accountID)
	return err
}


// --- Dynamic Custom Commands & Per-Command KV Store ---

// CustomCommandRecord stores a runtime command created via .addcommand.
// Kind is one of: "text", "api", "media", "js".
type CustomCommandRecord struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Body        string `json:"body"`
	APIURL      string `json:"apiUrl"`
	APIJSONPath string `json:"apiJsonPath"`
	MediaPath   string `json:"mediaPath"`
	MediaMime   string `json:"mediaMime"`
	MediaType   string `json:"mediaType"`
	OwnerOnly   bool   `json:"ownerOnly"`
	GroupOnly   bool   `json:"groupOnly"`
	AdminOnly   bool   `json:"adminOnly"`
	CreatedBy   string `json:"createdBy"`
	UpdatedAt   int64  `json:"updatedAt"`
}

func (s *BotStore) SaveCustomCommand(rec *CustomCommandRecord) error {
	if s == nil || rec == nil || strings.TrimSpace(rec.Name) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = time.Now().Unix()
	}
	_, err := s.db.Exec(`
		INSERT INTO custom_commands (
			name, kind, category, description, body, api_url, api_json_path,
			media_path, media_mime, media_type, owner_only, group_only, admin_only, created_by, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			kind = excluded.kind,
			category = excluded.category,
			description = excluded.description,
			body = excluded.body,
			api_url = excluded.api_url,
			api_json_path = excluded.api_json_path,
			media_path = excluded.media_path,
			media_mime = excluded.media_mime,
			media_type = excluded.media_type,
			owner_only = excluded.owner_only,
			group_only = excluded.group_only,
			admin_only = excluded.admin_only,
			created_by = excluded.created_by,
			updated_at = excluded.updated_at
	`, strings.ToLower(strings.TrimSpace(rec.Name)), rec.Kind, rec.Category, rec.Description,
		rec.Body, rec.APIURL, rec.APIJSONPath, rec.MediaPath, rec.MediaMime, rec.MediaType,
		boolInt(rec.OwnerOnly), boolInt(rec.GroupOnly), boolInt(rec.AdminOnly), rec.CreatedBy, rec.UpdatedAt)
	return err
}

func (s *BotStore) GetCustomCommand(name string) (*CustomCommandRecord, error) {
	if s == nil || strings.TrimSpace(name) == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var r CustomCommandRecord
	var ow, gr, ad int
	err := s.db.QueryRow(`
		SELECT name, kind, category, description, body, api_url, api_json_path,
		       media_path, media_mime, media_type, owner_only, group_only, admin_only, created_by, updated_at
		FROM custom_commands WHERE name = ?
	`, strings.ToLower(strings.TrimSpace(name))).Scan(
		&r.Name, &r.Kind, &r.Category, &r.Description, &r.Body, &r.APIURL, &r.APIJSONPath,
		&r.MediaPath, &r.MediaMime, &r.MediaType, &ow, &gr, &ad, &r.CreatedBy, &r.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.OwnerOnly = ow != 0
	r.GroupOnly = gr != 0
	r.AdminOnly = ad != 0
	return &r, nil
}

func (s *BotStore) ListCustomCommands() ([]*CustomCommandRecord, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT name, kind, category, description, body, api_url, api_json_path,
		       media_path, media_mime, media_type, owner_only, group_only, admin_only, created_by, updated_at
		FROM custom_commands ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CustomCommandRecord
	for rows.Next() {
		var r CustomCommandRecord
		var ow, gr, ad int
		if rows.Scan(
			&r.Name, &r.Kind, &r.Category, &r.Description, &r.Body, &r.APIURL, &r.APIJSONPath,
			&r.MediaPath, &r.MediaMime, &r.MediaType, &ow, &gr, &ad, &r.CreatedBy, &r.UpdatedAt,
		) == nil {
			r.OwnerOnly = ow != 0
			r.GroupOnly = gr != 0
			r.AdminOnly = ad != 0
			out = append(out, &r)
		}
	}
	return out, nil
}

func (s *BotStore) DeleteCustomCommand(name string) error {
	if s == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	n := strings.ToLower(strings.TrimSpace(name))
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.Exec(`DELETE FROM custom_cmd_kv WHERE cmd_name = ?`, n)
	_, err := s.db.Exec(`DELETE FROM custom_commands WHERE name = ?`, n)
	return err
}

func (s *BotStore) GetCustomKV(cmdName, key string) (string, bool) {
	if s == nil || cmdName == "" || key == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var val string
	err := s.db.QueryRow(`SELECT val FROM custom_cmd_kv WHERE cmd_name = ? AND key = ?`, strings.ToLower(cmdName), key).Scan(&val)
	if err != nil {
		return "", false
	}
	return val, true
}

func (s *BotStore) SetCustomKV(cmdName, key, val string) error {
	if s == nil || cmdName == "" || key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO custom_cmd_kv (cmd_name, key, val) VALUES (?, ?, ?)
		ON CONFLICT(cmd_name, key) DO UPDATE SET val = excluded.val
	`, strings.ToLower(cmdName), key, val)
	return err
}

func (s *BotStore) DeleteCustomKV(cmdName, key string) error {
	if s == nil || cmdName == "" || key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM custom_cmd_kv WHERE cmd_name = ? AND key = ?`, strings.ToLower(cmdName), key)
	return err
}
