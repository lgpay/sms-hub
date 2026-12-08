package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lgpay/sms-hub/server/internal/auth"
	"github.com/lgpay/sms-hub/server/internal/model"
	_ "modernc.org/sqlite"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrUnauthorized = errors.New("unauthorized")
	ErrConflict     = errors.New("conflict")
)

// Store wraps SQLite persistence for sms-hub.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at dbPath, enables WAL, and runs migrations.
func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single connection eliminates SQLITE_BUSY contention for single-node WAL writes.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{db: db}
	if err := s.initPragmas(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) initPragmas() error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA busy_timeout=5000;",
	}
	for _, p := range pragmas {
		if _, err := s.db.Exec(p); err != nil {
			return fmt.Errorf("exec %s: %w", p, err)
		}
	}
	return nil
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS admin_users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS admin_sessions (
			token_hash TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			expires_at INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			FOREIGN KEY(user_id) REFERENCES admin_users(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS devices (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,
			enabled INTEGER NOT NULL DEFAULT 1,
			model TEXT NOT NULL DEFAULT '',
			android_version TEXT NOT NULL DEFAULT '',
			app_version TEXT NOT NULL DEFAULT '',
			battery_level INTEGER NOT NULL DEFAULT -1,
			is_charging INTEGER NOT NULL DEFAULT 0,
			sims_json TEXT NOT NULL DEFAULT '[]',
			online INTEGER NOT NULL DEFAULT 0,
			last_seen_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS messages (
			id TEXT PRIMARY KEY,
			device_id TEXT NOT NULL,
			client_msg_id TEXT,
			direction TEXT NOT NULL,
			slot INTEGER NOT NULL DEFAULT 0,
			carrier TEXT NOT NULL DEFAULT '',
			address TEXT NOT NULL,
			body TEXT NOT NULL,
			status TEXT NOT NULL,
			error_msg TEXT NOT NULL DEFAULT '',
			msg_time INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			FOREIGN KEY(device_id) REFERENCES devices(id) ON DELETE CASCADE
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_device_client_msg_id
			ON messages(device_id, client_msg_id)
			WHERE client_msg_id IS NOT NULL AND client_msg_id != '';`,
		`CREATE INDEX IF NOT EXISTS idx_messages_device_time
			ON messages(device_id, msg_time DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_messages_address_time
			ON messages(address, msg_time DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_messages_time
			ON messages(msg_time DESC);`,
		`CREATE TABLE IF NOT EXISTS channels (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			device_scope TEXT NOT NULL DEFAULT 'all',
			filter_json TEXT NOT NULL DEFAULT '{}',
			config_json TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS system_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS forward_logs (
			id TEXT PRIMARY KEY,
			message_id TEXT,
			channel_id TEXT NOT NULL,
			status TEXT NOT NULL,
			response TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			FOREIGN KEY(message_id) REFERENCES messages(id) ON DELETE CASCADE,
			FOREIGN KEY(channel_id) REFERENCES channels(id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_forward_logs_created
			ON forward_logs(created_at DESC);`,
		`CREATE TABLE IF NOT EXISTS api_keys (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			key_prefix TEXT NOT NULL,
			key_hash TEXT NOT NULL UNIQUE,
			enabled INTEGER NOT NULL DEFAULT 1,
			last_used_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		);`,
	}

	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate failed: %w", err)
		}
	}
	if err := s.ensureColumn("channels", "filter_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureColumn(table, column, colDef string) error {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("inspect %s columns: %w", table, err)
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colDef)); err != nil {
		return fmt.Errorf("add %s.%s failed: %w", table, column, err)
	}
	return nil
}

// MarkAllDevicesOffline marks every device offline at startup so stale statuses do not persist across restarts.
func (s *Store) MarkAllDevicesOffline(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET online = 0 WHERE online != 0`)
	return err
}

// EnsureAdminUser creates the initial admin account if admin_users is empty.
// Returns (createdPassword, created, err).
func (s *Store) EnsureAdminUser(ctx context.Context, username, password string) (string, bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_users`).Scan(&count); err != nil {
		return "", false, err
	}
	if count > 0 {
		return "", false, nil
	}

	if strings.TrimSpace(username) == "" {
		username = "admin"
	}
	generated := false
	if password == "" {
		tok, err := auth.GenerateToken("", 8)
		if err != nil {
			return "", false, err
		}
		password = tok
		generated = true
	}

	hash, err := auth.HashPassword(password)
	if err != nil {
		return "", false, err
	}
	now := time.Now().UnixMilli()
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO admin_users (id, username, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		auth.NewUUID(), username, hash, now,
	)
	if err != nil {
		return "", false, err
	}
	if generated {
		return password, true, nil
	}
	return "", true, nil
}

// GetAdminByUsername loads an admin user by username.
func (s *Store) GetAdminByUsername(ctx context.Context, username string) (*model.AdminUser, error) {
	var u model.AdminUser
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, created_at FROM admin_users WHERE username = ?`,
		username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// GetAdminByID loads an admin user by ID.
func (s *Store) GetAdminByID(ctx context.Context, id string) (*model.AdminUser, error) {
	var u model.AdminUser
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, created_at FROM admin_users WHERE id = ?`,
		id,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// UpdateAdminPassword updates the admin user's password hash and revokes other sessions.
func (s *Store) UpdateAdminPassword(ctx context.Context, userID, newPasswordHash, keepSessionHash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE admin_users SET password_hash = ? WHERE id = ?`, newPasswordHash, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}

	if keepSessionHash != "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE user_id = ? AND token_hash != ?`, userID, keepSessionHash)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE user_id = ?`, userID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// CreateSession stores a hashed admin session token.
func (s *Store) CreateSession(ctx context.Context, userID, tokenHash string, expiresAt int64) error {
	now := time.Now().UnixMilli()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE expires_at <= ?`, now)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO admin_sessions (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		tokenHash, userID, expiresAt, now,
	)
	return err
}

// GetSessionUser validates a session token hash and returns the corresponding admin user.
func (s *Store) GetSessionUser(ctx context.Context, tokenHash string) (*model.AdminUser, error) {
	now := time.Now().UnixMilli()
	var u model.AdminUser
	err := s.db.QueryRowContext(ctx,
		`SELECT u.id, u.username, u.password_hash, u.created_at
		 FROM admin_sessions s
		 JOIN admin_users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND s.expires_at > ?`,
		tokenHash, now,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// DeleteSession removes an admin session token.
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// --- Devices ---

func scanDevice(scanner interface{ Scan(...any) error }) (*model.Device, error) {
	var d model.Device
	var enabledInt, batteryUnused, chargingUnused, onlineUnused int
	var simsJSON string
	err := scanner.Scan(
		&d.ID, &d.Name, &d.TokenHash, &enabledInt, &d.Model, &d.AndroidVersion, &d.AppVersion,
		&batteryUnused, &chargingUnused, &simsJSON, &onlineUnused, &d.LastSeenAt, &d.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	d.Enabled = enabledInt != 0
	d.Sims = parseSimsJSON(simsJSON)
	return &d, nil
}

func parseSimsJSON(raw string) []model.SimInfo {
	var sims []model.SimInfo
	if err := json.Unmarshal([]byte(raw), &sims); err != nil || sims == nil {
		return []model.SimInfo{}
	}
	return sims
}

// CreateDevice inserts a new device record with the provided hashed token.
func (s *Store) CreateDevice(ctx context.Context, name, tokenHash string) (*model.Device, error) {
	now := time.Now().UnixMilli()
	id := auth.NewUUID()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO devices (id, name, token_hash, enabled, sims_json, created_at) VALUES (?, ?, ?, 1, '[]', ?)`,
		id, name, tokenHash, now,
	)
	if err != nil {
		return nil, err
	}
	return s.GetDevice(ctx, id)
}

// GetDevice returns a device by ID.
func (s *Store) GetDevice(ctx context.Context, id string) (*model.Device, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, token_hash, enabled, model, android_version, app_version,
		        battery_level, is_charging, sims_json, online, last_seen_at, created_at
		 FROM devices WHERE id = ?`, id,
	)
	d, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// GetDeviceByTokenHash looks up a device by its SHA-256 token hash.
func (s *Store) GetDeviceByTokenHash(ctx context.Context, tokenHash string) (*model.Device, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, token_hash, enabled, model, android_version, app_version,
		        battery_level, is_charging, sims_json, online, last_seen_at, created_at
		 FROM devices WHERE token_hash = ?`, tokenHash,
	)
	d, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// ListDevices lists all devices sorted by creation time.
func (s *Store) ListDevices(ctx context.Context) ([]model.Device, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, token_hash, enabled, model, android_version, app_version,
		        battery_level, is_charging, sims_json, online, last_seen_at, created_at
		 FROM devices ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.Device, 0)
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// UpdateDeviceConfig updates a device's name, enabled flag, and custom SIM aliases.
func (s *Store) UpdateDeviceConfig(ctx context.Context, id string, name *string, enabled *bool, simAliases map[int]string) (*model.Device, error) {
	dev, err := s.GetDevice(ctx, id)
	if err != nil {
		return nil, err
	}
	if name != nil && strings.TrimSpace(*name) != "" {
		dev.Name = strings.TrimSpace(*name)
	}
	if enabled != nil {
		dev.Enabled = *enabled
	}
	if simAliases != nil {
		bySlot := make(map[int]int, len(dev.Sims))
		for i := range dev.Sims {
			bySlot[dev.Sims[i].Slot] = i
		}
		for slot, alias := range simAliases {
			clean := strings.TrimSpace(alias)
			if idx, ok := bySlot[slot]; ok {
				dev.Sims[idx].Alias = clean
			} else if clean != "" && slot > 0 {
				dev.Sims = append(dev.Sims, model.SimInfo{
					Slot:  slot,
					Alias: clean,
				})
			}
		}
	}
	simsBytes, _ := json.Marshal(dev.Sims)
	enabledInt := 0
	if dev.Enabled {
		enabledInt = 1
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE devices SET name = ?, enabled = ?, sims_json = ? WHERE id = ?`,
		dev.Name, enabledInt, string(simsBytes), id,
	)
	if err != nil {
		return nil, err
	}
	return s.GetDevice(ctx, id)
}

// ResetDeviceToken replaces the device's token hash.
func (s *Store) ResetDeviceToken(ctx context.Context, id, newTokenHash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET token_hash = ? WHERE id = ?`, newTokenHash, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteDevice removes a device and cascades its messages.
func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// mergeSimAliases merges incoming SIM info with existing custom aliases keyed by slot.
func mergeSimAliases(existing, incoming []model.SimInfo) []model.SimInfo {
	if incoming == nil {
		return existing
	}
	aliasBySlot := make(map[int]string, len(existing))
	for _, s := range existing {
		if s.Slot > 0 && strings.TrimSpace(s.Alias) != "" {
			aliasBySlot[s.Slot] = strings.TrimSpace(s.Alias)
		}
	}
	merged := make([]model.SimInfo, 0, len(incoming))
	for _, s := range incoming {
		if strings.TrimSpace(s.Alias) == "" {
			if a, ok := aliasBySlot[s.Slot]; ok {
				s.Alias = a
			}
		}
		merged = append(merged, s)
	}
	return merged
}

// UpdateDeviceMetadata updates device info from an HTTP push ping.
func (s *Store) UpdateDeviceMetadata(ctx context.Context, id string, p model.DeviceInfoPayload) (*model.Device, error) {
	dev, err := s.GetDevice(ctx, id)
	if err != nil {
		return nil, err
	}
	modelName := dev.Model
	if strings.TrimSpace(p.Model) != "" {
		modelName = strings.TrimSpace(p.Model)
	}
	androidVer := dev.AndroidVersion
	if strings.TrimSpace(p.AndroidVersion) != "" {
		androidVer = strings.TrimSpace(p.AndroidVersion)
	}
	appVer := dev.AppVersion
	if strings.TrimSpace(p.AppVersion) != "" {
		appVer = strings.TrimSpace(p.AppVersion)
	}
	mergedSims := dev.Sims
	if p.Sims != nil {
		mergedSims = mergeSimAliases(dev.Sims, p.Sims)
	}
	simsBytes, _ := json.Marshal(mergedSims)
	now := time.Now().UnixMilli()
	_, err = s.db.ExecContext(ctx,
		`UPDATE devices
		 SET model = ?, android_version = ?, app_version = ?, sims_json = ?, last_seen_at = ?
		 WHERE id = ?`,
		modelName, androidVer, appVer, string(simsBytes), now, id,
	)
	if err != nil {
		return nil, err
	}
	return s.GetDevice(ctx, id)
}

// TouchDeviceLastSeen updates last_seen_at on HTTP push activity.
func (s *Store) TouchDeviceLastSeen(ctx context.Context, id string) error {
	now := time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET last_seen_at = ? WHERE id = ?`, now, id)
	return err
}

// --- Messages ---

// InsertMessageIdempotent inserts a message if (device_id, client_msg_id) is new.
// Returns (inserted=true, err=nil) when newly inserted, or (inserted=false, err=nil) when deduplicated.
func (s *Store) InsertMessageIdempotent(ctx context.Context, msg *model.Message) (bool, error) {
	if msg.ID == "" {
		msg.ID = auth.NewUUID()
	}
	now := time.Now().UnixMilli()
	if msg.CreatedAt == 0 {
		msg.CreatedAt = now
	}
	if msg.MsgTime == 0 {
		msg.MsgTime = now
	}

	clientID := sql.NullString{
		String: strings.TrimSpace(msg.ClientMsgID),
		Valid:  strings.TrimSpace(msg.ClientMsgID) != "",
	}
	if !clientID.Valid {
		// Deduplicate clients without client_msg_id (e.g. iOS Shortcuts hitting multiple keyword rules)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return false, err
		}
		defer func() { _ = tx.Rollback() }()

		var existingID string
		cutoff := now - 30_000
		err = tx.QueryRowContext(ctx,
			`SELECT id FROM messages
			 WHERE device_id = ? AND direction = ? AND address = ? AND body = ? AND created_at >= ?
			 ORDER BY created_at DESC LIMIT 1`,
			msg.DeviceID, msg.Direction, msg.Address, msg.Body, cutoff,
		).Scan(&existingID)
		if err == nil {
			msg.ID = existingID
			return false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO messages (
				id, device_id, client_msg_id, direction, slot, carrier, address, body, status, error_msg, msg_time, created_at
			) VALUES (?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			msg.ID, msg.DeviceID, msg.Direction, msg.Slot, msg.Carrier,
			msg.Address, msg.Body, msg.Status, msg.ErrorMsg, msg.MsgTime, msg.CreatedAt,
		)
		if err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return true, nil
	}

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (
			id, device_id, client_msg_id, direction, slot, carrier, address, body, status, error_msg, msg_time, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, client_msg_id)
		WHERE client_msg_id IS NOT NULL AND client_msg_id != '' DO NOTHING`,
		msg.ID, msg.DeviceID, clientID, msg.Direction, msg.Slot, msg.Carrier,
		msg.Address, msg.Body, msg.Status, msg.ErrorMsg, msg.MsgTime, msg.CreatedAt,
	)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

// InsertMessageBatchIdempotent inserts historical synced messages inside one transaction without triggering forwards.
func (s *Store) InsertMessageBatchIdempotent(ctx context.Context, msgs []model.Message) (int, error) {
	if len(msgs) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO messages (
			id, device_id, client_msg_id, direction, slot, carrier, address, body, status, error_msg, msg_time, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, client_msg_id)
		WHERE client_msg_id IS NOT NULL AND client_msg_id != '' DO NOTHING`,
	)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	now := time.Now().UnixMilli()
	inserted := 0
	for i := range msgs {
		m := msgs[i]
		if m.ID == "" {
			m.ID = auth.NewUUID()
		}
		if m.CreatedAt == 0 {
			m.CreatedAt = now
		}
		if m.MsgTime == 0 {
			m.MsgTime = now
		}
		clientID := sql.NullString{
			String: strings.TrimSpace(m.ClientMsgID),
			Valid:  strings.TrimSpace(m.ClientMsgID) != "",
		}
		res, err := stmt.ExecContext(ctx,
			m.ID, m.DeviceID, clientID, m.Direction, m.Slot, m.Carrier,
			m.Address, m.Body, m.Status, m.ErrorMsg, m.MsgTime, m.CreatedAt,
		)
		if err != nil {
			return inserted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return inserted, err
	}
	return inserted, nil
}

// GetMessage returns a single message joined with device metadata.
func (s *Store) GetMessage(ctx context.Context, id string) (*model.Message, error) {
	var m model.Message
	var clientID sql.NullString
	var deviceName, simsJSON sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT m.id, m.device_id, d.name, d.sims_json, m.client_msg_id, m.direction,
		        m.slot, m.carrier, m.address, m.body, m.status, m.error_msg, m.msg_time, m.created_at
		 FROM messages m
		 LEFT JOIN devices d ON d.id = m.device_id
		 WHERE m.id = ?`, id,
	).Scan(
		&m.ID, &m.DeviceID, &deviceName, &simsJSON, &clientID, &m.Direction,
		&m.Slot, &m.Carrier, &m.Address, &m.Body, &m.Status, &m.ErrorMsg, &m.MsgTime, &m.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.ClientMsgID = clientID.String
	m.DeviceName = deviceName.String
	m.SimAlias = resolveSimAlias(simsJSON.String, m.Slot)
	return &m, nil
}

func resolveSimAlias(simsJSON string, slot int) string {
	if simsJSON == "" || slot <= 0 {
		return ""
	}
	for _, s := range parseSimsJSON(simsJSON) {
		if s.Slot == slot {
			return strings.TrimSpace(s.Alias)
		}
	}
	return ""
}

// ListMessages queries messages with filtering and pagination, returning (items, total, err).
func (s *Store) ListMessages(ctx context.Context, f model.MessageFilter) ([]model.Message, int, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any

	if strings.TrimSpace(f.DeviceID) != "" {
		conds = append(conds, "m.device_id = ?")
		args = append(args, strings.TrimSpace(f.DeviceID))
	}
	if f.Slot > 0 {
		conds = append(conds, "m.slot = ?")
		args = append(args, f.Slot)
	}
	if strings.TrimSpace(f.Direction) != "" {
		conds = append(conds, "m.direction = ?")
		args = append(args, strings.TrimSpace(f.Direction))
	}
	if strings.TrimSpace(f.Address) != "" {
		conds = append(conds, "m.address LIKE ?")
		args = append(args, "%"+strings.TrimSpace(f.Address)+"%")
	}
	if strings.TrimSpace(f.Query) != "" {
		q := "%" + strings.TrimSpace(f.Query) + "%"
		conds = append(conds, "(m.body LIKE ? OR m.address LIKE ?)")
		args = append(args, q, q)
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	countSQL := `SELECT COUNT(*) FROM messages m ` + where
	if err := s.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	querySQL := `SELECT m.id, m.device_id, d.name, d.sims_json, m.client_msg_id, m.direction,
	                    m.slot, m.carrier, m.address, m.body, m.status, m.error_msg, m.msg_time, m.created_at
	             FROM messages m
	             LEFT JOIN devices d ON d.id = m.device_id ` +
		where + ` ORDER BY m.msg_time DESC, m.created_at DESC LIMIT ? OFFSET ?`

	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, querySQL, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]model.Message, 0)
	for rows.Next() {
		var m model.Message
		var clientID, deviceName, simsJSON sql.NullString
		if err := rows.Scan(
			&m.ID, &m.DeviceID, &deviceName, &simsJSON, &clientID, &m.Direction,
			&m.Slot, &m.Carrier, &m.Address, &m.Body, &m.Status, &m.ErrorMsg, &m.MsgTime, &m.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		m.ClientMsgID = clientID.String
		m.DeviceName = deviceName.String
		m.SimAlias = resolveSimAlias(simsJSON.String, m.Slot)
		items = append(items, m)
	}
	return items, total, rows.Err()
}

const settingMaxRetainedMessages = "max_retained_messages"

// GetMaxRetainedMessages returns the configured max stored message count (0 = unlimited).
func (s *Store) GetMaxRetainedMessages(ctx context.Context) (int, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT value FROM system_settings WHERE key = ?`, settingMaxRetainedMessages,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DefaultMaxRetainedMessages, nil
	}
	if err != nil {
		return model.DefaultMaxRetainedMessages, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return model.DefaultMaxRetainedMessages, nil
	}
	return n, nil
}

// PruneMessages deletes older messages exceeding maxCount (0 or negative disables pruning).
func (s *Store) PruneMessages(ctx context.Context, maxCount int) (int, error) {
	if maxCount <= 0 {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM messages
		 WHERE id NOT IN (
			SELECT id FROM messages
			ORDER BY msg_time DESC, created_at DESC, id DESC
			LIMIT ?
		 )`,
		maxCount,
	)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	return int(affected), nil
}

// EnforceMessageRetention prunes stored messages according to the configured retention setting.
func (s *Store) EnforceMessageRetention(ctx context.Context) (int, error) {
	maxCount, err := s.GetMaxRetainedMessages(ctx)
	if err != nil {
		return 0, err
	}
	return s.PruneMessages(ctx, maxCount)
}

// SetMaxRetainedMessages persists the retention limit (0 = unlimited) and immediately prunes excess messages.
func (s *Store) SetMaxRetainedMessages(ctx context.Context, maxCount int) (int, error) {
	if maxCount < 0 {
		maxCount = 0
	}
	now := time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO system_settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		settingMaxRetainedMessages, strconv.Itoa(maxCount), now,
	)
	if err != nil {
		return 0, err
	}
	return s.PruneMessages(ctx, maxCount)
}

// DeleteMessagesByIDs deletes messages matching any of the provided IDs and returns the deleted count.
func (s *Store) DeleteMessagesByIDs(ctx context.Context, ids []string) (int, error) {
	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) == 0 {
		return 0, nil
	}

	const chunkSize = 500
	totalDeleted := 0
	for start := 0; start < len(cleaned); start += chunkSize {
		end := start + chunkSize
		if end > len(cleaned) {
			end = len(cleaned)
		}
		chunk := cleaned[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		res, err := s.db.ExecContext(ctx,
			fmt.Sprintf(`DELETE FROM messages WHERE id IN (%s)`, placeholders),
			args...,
		)
		if err != nil {
			return totalDeleted, err
		}
		affected, _ := res.RowsAffected()
		totalDeleted += int(affected)
	}
	return totalDeleted, nil
}

// --- Channels ---

func scanChannel(scanner interface{ Scan(...any) error }) (*model.Channel, error) {
	var c model.Channel
	var enabledInt int
	var scopeRaw, filterRaw, cfgRaw string
	err := scanner.Scan(&c.ID, &c.Name, &c.Type, &enabledInt, &scopeRaw, &filterRaw, &cfgRaw, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, err
	}
	c.Enabled = enabledInt != 0
	c.DeviceScope = model.ParseDeviceScope(scopeRaw)
	if strings.TrimSpace(filterRaw) != "" {
		_ = json.Unmarshal([]byte(filterRaw), &c.Filter)
	}
	c.Filter = model.CleanChannelFilter(c.Filter)
	c.Config = json.RawMessage(cfgRaw)
	return &c, nil
}

// CreateChannel persists a new forwarding channel.
func (s *Store) CreateChannel(ctx context.Context, c *model.Channel) (*model.Channel, error) {
	if c.ID == "" {
		c.ID = auth.NewUUID()
	}
	now := time.Now().UnixMilli()
	c.CreatedAt = now
	c.UpdatedAt = now
	c.Filter = model.CleanChannelFilter(c.Filter)
	filterBytes, _ := json.Marshal(c.Filter)
	enabledInt := 0
	if c.Enabled {
		enabledInt = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO channels (id, name, type, enabled, device_scope, filter_json, config_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Name, c.Type, enabledInt, c.DeviceScope.String(), string(filterBytes), string(c.Config), c.CreatedAt, c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return s.GetChannel(ctx, c.ID)
}

// GetChannel loads a channel by ID.
func (s *Store) GetChannel(ctx context.Context, id string) (*model.Channel, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, type, enabled, device_scope, filter_json, config_json, created_at, updated_at
		 FROM channels WHERE id = ?`, id,
	)
	c, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// ListChannels lists all configured channels.
func (s *Store) ListChannels(ctx context.Context) ([]model.Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, type, enabled, device_scope, filter_json, config_json, created_at, updated_at
		 FROM channels ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.Channel, 0)
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// ListMatchingEnabledChannels returns all enabled channels whose device_scope matches deviceID.
func (s *Store) ListMatchingEnabledChannels(ctx context.Context, deviceID string) ([]model.Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, type, enabled, device_scope, filter_json, config_json, created_at, updated_at
		 FROM channels WHERE enabled = 1 ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.Channel, 0)
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		if c.DeviceScope.Matches(deviceID) {
			out = append(out, *c)
		}
	}
	return out, rows.Err()
}

// UpdateChannel updates an existing channel record.
func (s *Store) UpdateChannel(ctx context.Context, c *model.Channel) (*model.Channel, error) {
	c.UpdatedAt = time.Now().UnixMilli()
	c.Filter = model.CleanChannelFilter(c.Filter)
	filterBytes, _ := json.Marshal(c.Filter)
	enabledInt := 0
	if c.Enabled {
		enabledInt = 1
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE channels
		 SET name = ?, type = ?, enabled = ?, device_scope = ?, filter_json = ?, config_json = ?, updated_at = ?
		 WHERE id = ?`,
		c.Name, c.Type, enabledInt, c.DeviceScope.String(), string(filterBytes), string(c.Config), c.UpdatedAt, c.ID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetChannel(ctx, c.ID)
}

// DeleteChannel deletes a channel by ID.
func (s *Store) DeleteChannel(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM channels WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Forward Logs ---

// InsertForwardLog stores a channel forwarding attempt result.
func (s *Store) InsertForwardLog(ctx context.Context, l *model.ForwardLog) error {
	if l.ID == "" {
		l.ID = auth.NewUUID()
	}
	if l.CreatedAt == 0 {
		l.CreatedAt = time.Now().UnixMilli()
	}
	msgID := sql.NullString{
		String: strings.TrimSpace(l.MessageID),
		Valid:  strings.TrimSpace(l.MessageID) != "",
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO forward_logs (id, message_id, channel_id, status, response, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		l.ID, msgID, l.ChannelID, l.Status, l.Response, l.CreatedAt,
	)
	return err
}

// ListForwardLogs returns recent channel delivery logs.
func (s *Store) ListForwardLogs(ctx context.Context, channelID string, limit int) ([]model.ForwardLog, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(channelID) != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT f.id, COALESCE(f.message_id, ''), f.channel_id, COALESCE(c.name, ''), COALESCE(c.type, ''),
			        f.status, f.response, f.created_at
			 FROM forward_logs f
			 LEFT JOIN channels c ON c.id = f.channel_id
			 WHERE f.channel_id = ?
			 ORDER BY f.created_at DESC LIMIT ?`,
			strings.TrimSpace(channelID), limit,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT f.id, COALESCE(f.message_id, ''), f.channel_id, COALESCE(c.name, ''), COALESCE(c.type, ''),
			        f.status, f.response, f.created_at
			 FROM forward_logs f
			 LEFT JOIN channels c ON c.id = f.channel_id
			 ORDER BY f.created_at DESC LIMIT ?`,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.ForwardLog, 0)
	for rows.Next() {
		var l model.ForwardLog
		if err := rows.Scan(&l.ID, &l.MessageID, &l.ChannelID, &l.ChannelName, &l.ChannelType, &l.Status, &l.Response, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// --- API Keys ---

// CreateAPIKey inserts a new API key record.
func (s *Store) CreateAPIKey(ctx context.Context, name, keyPrefix, keyHash string) (*model.APIKey, error) {
	id := auth.NewUUID()
	now := time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_keys (id, name, key_prefix, key_hash, enabled, last_used_at, created_at)
		 VALUES (?, ?, ?, ?, 1, 0, ?)`,
		id, name, keyPrefix, keyHash, now,
	)
	if err != nil {
		return nil, err
	}
	return s.GetAPIKey(ctx, id)
}

// GetAPIKey returns an API key by ID.
func (s *Store) GetAPIKey(ctx context.Context, id string) (*model.APIKey, error) {
	var k model.APIKey
	var enabledInt int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, key_prefix, key_hash, enabled, last_used_at, created_at
		 FROM api_keys WHERE id = ?`, id,
	).Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.KeyHash, &enabledInt, &k.LastUsedAt, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	k.Enabled = enabledInt != 0
	return &k, nil
}

// GetAPIKeyByHash looks up an API key by SHA-256 hash and touches last_used_at if enabled.
func (s *Store) GetAPIKeyByHash(ctx context.Context, keyHash string) (*model.APIKey, error) {
	var k model.APIKey
	var enabledInt int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, key_prefix, key_hash, enabled, last_used_at, created_at
		 FROM api_keys WHERE key_hash = ?`, keyHash,
	).Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.KeyHash, &enabledInt, &k.LastUsedAt, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	k.Enabled = enabledInt != 0
	if k.Enabled {
		now := time.Now().UnixMilli()
		_, _ = s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, now, k.ID)
		k.LastUsedAt = now
	}
	return &k, nil
}

// ListAPIKeys returns all API keys ordered by creation time.
func (s *Store) ListAPIKeys(ctx context.Context) ([]model.APIKey, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, key_prefix, key_hash, enabled, last_used_at, created_at
		 FROM api_keys ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]model.APIKey, 0)
	for rows.Next() {
		var k model.APIKey
		var enabledInt int
		if err := rows.Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.KeyHash, &enabledInt, &k.LastUsedAt, &k.CreatedAt); err != nil {
			return nil, err
		}
		k.Enabled = enabledInt != 0
		out = append(out, k)
	}
	return out, rows.Err()
}

// UpdateAPIKey updates an API key's name and enabled flag.
func (s *Store) UpdateAPIKey(ctx context.Context, id string, name *string, enabled *bool) (*model.APIKey, error) {
	k, err := s.GetAPIKey(ctx, id)
	if err != nil {
		return nil, err
	}
	if name != nil && strings.TrimSpace(*name) != "" {
		k.Name = strings.TrimSpace(*name)
	}
	if enabled != nil {
		k.Enabled = *enabled
	}
	enabledInt := 0
	if k.Enabled {
		enabledInt = 1
	}
	_, err = s.db.ExecContext(ctx, `UPDATE api_keys SET name = ?, enabled = ? WHERE id = ?`, k.Name, enabledInt, id)
	if err != nil {
		return nil, err
	}
	return s.GetAPIKey(ctx, id)
}

// DeleteAPIKey removes an API key.
func (s *Store) DeleteAPIKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
