// Package store manages persistent SQLite state with 100% schema compatibility
// with NodePanel v1.x/v2.0, plus v2.1 quota/expiry, daily traffic trends,
// audit log queries, and safe online WAL backups.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"

	"github.com/Enteral11/nodepanel/internal/brand"
)

const (
	MinAdminPasswordBytes = 8
	MaxAdminPasswordBytes = 72
	TimeLayout            = "2006-01-02 15:04:05"
	DateLayout            = "2006-01-02"
)

var ClientNameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

// ConfigKeys lists every setting whose change requires rebuilding sing-box config.
var ConfigKeys = map[string]bool{
	"public_host": true, "protocols": true, "hy2_obfs": true, "reality_sni": true,
	"relay_type": true, "relay_server": true, "relay_port": true, "relay_username": true,
	"relay_password": true, "relay_udp": true,
	"uplink_type": true, "uplink_server": true, "uplink_port": true, "uplink_uuid": true,
	"uplink_password": true, "uplink_sni": true, "uplink_public_key": true,
	"uplink_short_id": true, "uplink_obfs": true, "uplink_hy2_obfs": true,
	"uplink_allow_private": true,
	"listen_port_vless-reality": true, "listen_port_hysteria2": true,
	"listen_port_anytls": true, "listen_port_tuic": true,
	"public_port_vless-reality": true, "public_port_hysteria2": true,
	"public_port_anytls": true, "public_port_tuic": true,
}

var DefaultSettings = map[string]string{
	"public_host":               "",
	"protocols":                 "vless-reality,hysteria2",
	"hy2_obfs":                  "",
	"reality_sni":               "",
	"reality_private_key":       "",
	"reality_public_key":        "",
	"reality_short_id":          "",
	"session_days":              "30",
	"session_epoch":             "0",
	"update_repo":               "Enteral11/nodepanel",
	"installed_release":         "v" + brand.Version,
	"reality_sni_ok":            "1",
	"relay_type":                "",
	"relay_server":              "",
	"relay_port":                "",
	"relay_username":            "",
	"relay_password":            "",
	"relay_udp":                 "0",
	"relay_ok":                  "1",
	"uplink_type":               "",
	"uplink_server":             "",
	"uplink_port":               "",
	"uplink_uuid":               "",
	"uplink_password":           "",
	"uplink_sni":                "",
	"uplink_public_key":         "",
	"uplink_short_id":           "",
	"uplink_hy2_obfs":           "",
	"uplink_allow_private":      "0",
	"uplink_ok":                 "1",
	"listen_port_vless-reality": "",
	"listen_port_hysteria2":     "",
	"listen_port_anytls":        "",
	"listen_port_tuic":          "",
	"public_port_vless-reality": "",
	"public_port_hysteria2":     "",
	"public_port_anytls":        "",
	"public_port_tuic":          "",
	"panel_allow_self_signed":   "0",
	"node_prefix":               "",
	"totp_enabled":              "0",
	"totp_secret":               "",
	"totp_recovery_hashes":      "",
	"tg_bot_token":              "",
	"tg_chat_id":                "",
	"webhook_url":               "",
	"notify_events":             "quota,login_fail,cert",
	"cert_warn_day":             "",
}

// Client represents a VPN user account with optional traffic quota, monthly reset day, note, and expiration date.
type Client struct {
	ID             int64
	Name           string
	UUID           string
	Password       string
	SubToken       string
	GuideToken     string
	Enabled        bool
	CreatedAt      string
	QuotaBytes     int64  // 0 = unlimited
	ExpiresAt      string // "" = never, otherwise YYYY-MM-DD (inclusive end of day)
	Note           string // optional human-readable label (e.g. "老妈 iPhone")
	ResetDay       int    // 0 = disabled, 1..28 = auto reset traffic on this day each month
	LastResetMonth string // YYYY-MM of most recent automatic monthly reset
	Warned80       bool   // true once 80% quota notification has been dispatched for current cycle
}

// IsExpired reports whether the client's optional expiry date has passed.
func (c Client) IsExpired(now time.Time) bool {
	if c.ExpiresAt == "" {
		return false
	}
	t, err := time.ParseInLocation(DateLayout, c.ExpiresAt, time.Local)
	if err != nil {
		return false
	}
	// Valid through 23:59:59 of ExpiresAt.
	return now.After(t.Add(24*time.Hour - time.Second))
}

// ExpireUnix returns Unix timestamp for Subscription-Userinfo header (0 = unlimited).
func (c Client) ExpireUnix() int64 {
	if c.ExpiresAt == "" {
		return 0
	}
	t, err := time.ParseInLocation(DateLayout, c.ExpiresAt, time.Local)
	if err != nil {
		return 0
	}
	return t.Add(24*time.Hour - time.Second).Unix()
}

// Traffic stores accumulated bytes and last activity timestamp for a client.
type Traffic struct {
	Name     string
	Uplink   int64
	Downlink int64
	LastSeen string
}

// DailyTraffic stores aggregated total server traffic for one calendar day (YYYY-MM-DD).
type DailyTraffic struct {
	Day      string
	Uplink   int64
	Downlink int64
}

// OperationLog represents one admin audit event.
type OperationLog struct {
	ID        int64
	Action    string
	Target    string
	Result    string
	Message   string
	CreatedAt string
}

// LoginLog represents one admin login attempt.
type LoginLog struct {
	ID        int64
	Username  string
	IP        string
	Success   bool
	Message   string
	CreatedAt string
}

// Credentials holds rotatable client secrets.
type Credentials struct {
	UUID       string
	Password   string
	SubToken   string
	GuideToken string
}

// Store wraps the SQLite database connection pool.
type Store struct {
	db     *sql.DB
	dbPath string
}

// Open initializes or migrates panel.db inside dataRoot/web/panel.db.
func Open(dataRoot string) (*Store, error) {
	webDir := filepath.Join(dataRoot, "web")
	if err := os.MkdirAll(webDir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(webDir, "panel.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, dbPath: dbPath}
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.hardenPerms()
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) Path() string { return s.dbPath }

func (s *Store) hardenPerms() {
	dir := filepath.Dir(s.dbPath)
	_ = os.Chmod(filepath.Dir(dir), 0o700)
	_ = os.Chmod(dir, 0o700)
	if matches, err := filepath.Glob(filepath.Join(dir, "panel.db*")); err == nil {
		for _, m := range matches {
			_ = os.Chmod(m, 0o600)
		}
	}
}

func nowStamp() string { return time.Now().Format(TimeLayout) }

func NewSubToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomURLSafe(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Store) init() error {
	schema := `
	CREATE TABLE IF NOT EXISTS admins (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT
	);
	CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS clients (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL UNIQUE,
		uuid TEXT NOT NULL,
		password TEXT NOT NULL,
		sub_token TEXT NOT NULL UNIQUE,
		guide_token TEXT NOT NULL UNIQUE,
		enabled INTEGER NOT NULL DEFAULT 1,
		created_at TEXT NOT NULL,
		quota_bytes INTEGER NOT NULL DEFAULT 0,
		expires_at TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		reset_day INTEGER NOT NULL DEFAULT 0,
		last_reset_month TEXT NOT NULL DEFAULT '',
		warned_80 INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS operation_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		action TEXT NOT NULL, target TEXT, result TEXT, message TEXT,
		created_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS login_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT, ip TEXT, success INTEGER, message TEXT,
		created_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS traffic (
		name TEXT PRIMARY KEY,
		uplink INTEGER NOT NULL DEFAULT 0,
		downlink INTEGER NOT NULL DEFAULT 0,
		last_seen TEXT
	);
	CREATE TABLE IF NOT EXISTS daily_traffic (
		day TEXT PRIMARY KEY,
		uplink INTEGER NOT NULL DEFAULT 0,
		downlink INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_login_logs_ip ON login_logs(ip, created_at);
	`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	for k, v := range DefaultSettings {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES (?,?)`, k, v); err != nil {
			return err
		}
	}
	return s.migrateClients()
}

func (s *Store) migrateClients() error {
	rows, err := s.db.Query(`PRAGMA table_info(clients)`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			cols[name] = true
		}
	}
	_ = rows.Close()
	if !cols["guide_token"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN guide_token TEXT`); err != nil {
			return err
		}
	}
	if !cols["quota_bytes"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN quota_bytes INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !cols["expires_at"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN expires_at TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !cols["note"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN note TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !cols["reset_day"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN reset_day INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !cols["last_reset_month"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN last_reset_month TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !cols["warned_80"] {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN warned_80 INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	var ids []int64
	if r2, err := s.db.Query(`SELECT id FROM clients WHERE guide_token IS NULL OR guide_token = ''`); err == nil {
		for r2.Next() {
			var id int64
			if err := r2.Scan(&id); err == nil {
				ids = append(ids, id)
			}
		}
		_ = r2.Close()
	}
	for _, id := range ids {
		_, _ = s.db.Exec(`UPDATE clients SET guide_token = ? WHERE id = ?`, NewSubToken(), id)
	}
	_, err = s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_clients_guide_token ON clients(guide_token)`)
	return err
}

// --- Settings ---

func (s *Store) GetSetting(key, def string) string {
	var val string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val); err != nil {
		return def
	}
	return val
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(
		`INSERT INTO settings(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		key, value,
	)
	return err
}

func (s *Store) SetSettings(values map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO settings(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for k, v := range values {
		if _, err := stmt.Exec(k, v); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) AllSettings() map[string]string {
	out := make(map[string]string, len(DefaultSettings))
	for k, v := range DefaultSettings {
		out[k] = v
	}
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err == nil {
			out[k] = v
		}
	}
	return out
}

func (s *Store) GetSessionEpoch() int {
	n, _ := strconv.Atoi(s.GetSetting("session_epoch", "0"))
	return n
}

func (s *Store) BumpSessionEpoch() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE settings SET value = CAST(value AS INTEGER) + 1 WHERE key = 'session_epoch'`); err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	var val string
	if err := tx.QueryRow(`SELECT value FROM settings WHERE key = 'session_epoch'`).Scan(&val); err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	n, _ := strconv.Atoi(val)
	return n, nil
}

// --- Clients ---

const clientCols = `id,name,uuid,password,sub_token,guide_token,enabled,created_at,COALESCE(quota_bytes,0),COALESCE(expires_at,''),COALESCE(note,''),COALESCE(reset_day,0),COALESCE(last_reset_month,''),COALESCE(warned_80,0)`

func scanClient(scanner interface{ Scan(...any) error }) (*Client, error) {
	var c Client
	var enabled, warned int
	if err := scanner.Scan(&c.ID, &c.Name, &c.UUID, &c.Password, &c.SubToken, &c.GuideToken,
		&enabled, &c.CreatedAt, &c.QuotaBytes, &c.ExpiresAt, &c.Note, &c.ResetDay, &c.LastResetMonth, &warned); err != nil {
		return nil, err
	}
	c.Enabled = enabled != 0
	c.Warned80 = warned != 0
	return &c, nil
}

func (s *Store) ListClients() ([]Client, error) {
	rows, err := s.db.Query(`SELECT ` + clientCols + ` FROM clients ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Client
	for rows.Next() {
		c, err := scanClient(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *c)
	}
	return list, nil
}

func (s *Store) GetClient(name string) (*Client, error) {
	row := s.db.QueryRow(`SELECT `+clientCols+` FROM clients WHERE name=?`, name)
	c, err := scanClient(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *Store) GetClientBySubToken(token string) (*Client, error) {
	row := s.db.QueryRow(`SELECT `+clientCols+` FROM clients WHERE sub_token=?`, token)
	c, err := scanClient(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *Store) GetClientByGuideToken(token string) (*Client, error) {
	row := s.db.QueryRow(`SELECT `+clientCols+` FROM clients WHERE guide_token=?`, token)
	c, err := scanClient(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *Store) AddClient(name string) (bool, error) {
	return s.AddClientWithLimits(name, 0, "")
}

func (s *Store) AddClientWithLimits(name string, quotaBytes int64, expiresAt string) (bool, error) {
	return s.AddClientFull(name, quotaBytes, expiresAt, "", 0)
}

func clampResetDay(day int) int {
	if day < 1 {
		return 0
	}
	if day > 28 {
		return 28
	}
	return day
}

func (s *Store) AddClientFull(name string, quotaBytes int64, expiresAt, note string, resetDay int) (bool, error) {
	if quotaBytes < 0 {
		quotaBytes = 0
	}
	resetDay = clampResetDay(resetDay)
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 64 {
		note = string([]rune(note)[:64])
	}
	lastReset := ""
	if resetDay > 0 {
		// Initialize to current month if today is already >= resetDay so a freshly added client isn't immediately reset.
		now := time.Now()
		if now.Day() >= resetDay {
			lastReset = now.Format("2006-01")
		}
	}
	_, err := s.db.Exec(
		`INSERT INTO clients(name,uuid,password,sub_token,guide_token,enabled,created_at,quota_bytes,expires_at,note,reset_day,last_reset_month,warned_80) VALUES (?,?,?,?,?,1,?,?,?,?,?,?,0)`,
		name, uuid.NewString(), randomURLSafe(16), NewSubToken(), NewSubToken(), nowStamp(), quotaBytes, expiresAt, note, resetDay, lastReset,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *Store) UpdateClientLimits(name string, quotaBytes int64, expiresAt string) error {
	if quotaBytes < 0 {
		quotaBytes = 0
	}
	_, err := s.db.Exec(`UPDATE clients SET quota_bytes=?, expires_at=?, warned_80=0 WHERE name=?`, quotaBytes, expiresAt, name)
	return err
}

func (s *Store) UpdateClientLimitsAndMeta(name string, quotaBytes int64, expiresAt, note string, resetDay int) error {
	if quotaBytes < 0 {
		quotaBytes = 0
	}
	resetDay = clampResetDay(resetDay)
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 64 {
		note = string([]rune(note)[:64])
	}
	_, err := s.db.Exec(
		`UPDATE clients SET quota_bytes=?, expires_at=?, note=?, reset_day=?, warned_80=0 WHERE name=?`,
		quotaBytes, expiresAt, note, resetDay, name,
	)
	return err
}

// ResetClientTraffic zeroes accumulated uplink/downlink for a client and clears its 80% warning flag.
// If reenable is true and the client is not expired, it also re-enables the client.
func (s *Store) ResetClientTraffic(name string, reenable bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO traffic(name,uplink,downlink,last_seen) VALUES (?,0,0,'') ON CONFLICT(name) DO UPDATE SET uplink=0, downlink=0`, name); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`UPDATE clients SET warned_80=0 WHERE name=?`, name); err != nil {
		_ = tx.Rollback()
		return err
	}
	if reenable {
		if _, err := tx.Exec(`UPDATE clients SET enabled=1 WHERE name=?`, name); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ProcessMonthlyResets resets traffic for clients whose reset_day (1..28) has arrived for the current month.
// Returns names of clients that were reset (and potentially re-enabled).
func (s *Store) ProcessMonthlyResets() ([]string, error) {
	return s.ProcessMonthlyResetsAt(time.Now())
}

func (s *Store) ProcessMonthlyResetsAt(now time.Time) ([]string, error) {
	clients, err := s.ListClients()
	if err != nil {
		return nil, err
	}
	ym := now.Format("2006-01")
	day := now.Day()
	var resetNames []string
	for _, c := range clients {
		if c.ResetDay < 1 || c.ResetDay > 28 {
			continue
		}
		if day < c.ResetDay || c.LastResetMonth == ym {
			continue
		}
		reenable := !c.IsExpired(now)
		if err := s.ResetClientTraffic(c.Name, reenable); err != nil {
			return resetNames, err
		}
		_, _ = s.db.Exec(`UPDATE clients SET last_reset_month=? WHERE name=?`, ym, c.Name)
		s.LogAction("monthly reset", c.Name, "ok", fmt.Sprintf("每月 %d 日自动清零流量", c.ResetDay))
		resetNames = append(resetNames, c.Name)
	}
	return resetNames, nil
}

// CheckQuotaWarnings finds enabled clients that reached 80%..99% of quota without prior alert,
// marks them warned_80=1, and returns them for notification dispatch.
func (s *Store) CheckQuotaWarnings() ([]Client, error) {
	clients, err := s.ListClients()
	if err != nil {
		return nil, err
	}
	traffic := s.AllTraffic()
	var warned []Client
	for _, c := range clients {
		if !c.Enabled || c.QuotaBytes <= 0 || c.Warned80 {
			continue
		}
		tr := traffic[c.Name]
		used := tr.Uplink + tr.Downlink
		if used*100 >= c.QuotaBytes*80 && used < c.QuotaBytes {
			if _, err := s.db.Exec(`UPDATE clients SET warned_80=1 WHERE name=?`, c.Name); err == nil {
				c.Warned80 = true
				warned = append(warned, c)
			}
		}
	}
	return warned, nil
}

// RecentFailedLoginsFromIP counts failed login attempts from an IP within windowSec.
func (s *Store) RecentFailedLoginsFromIP(ip string, windowSec int) int {
	cutoff := time.Now().Add(-time.Duration(windowSec) * time.Second).Format(TimeLayout)
	var cnt int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM login_logs WHERE ip=? AND success=0 AND created_at>=?`, ip, cutoff).Scan(&cnt)
	return cnt
}

func (s *Store) SetClientEnabled(name string, enabled bool) error {
	val := 0
	if enabled {
		val = 1
	}
	_, err := s.db.Exec(`UPDATE clients SET enabled=? WHERE name=?`, val, name)
	return err
}

// EnforceLimits pauses any enabled clients that exceeded their quota or expiry date.
// Returns the names of newly paused clients.
func (s *Store) EnforceLimits() ([]string, error) {
	clients, err := s.ListClients()
	if err != nil {
		return nil, err
	}
	traffic := s.AllTraffic()
	now := time.Now()
	var paused []string
	for _, c := range clients {
		if !c.Enabled {
			continue
		}
		tr := traffic[c.Name]
		overQuota := c.QuotaBytes > 0 && (tr.Uplink+tr.Downlink) >= c.QuotaBytes
		if overQuota || c.IsExpired(now) {
			if err := s.SetClientEnabled(c.Name, false); err == nil {
				reason := "到期自动暂停"
				if overQuota {
					reason = "超出流量上限自动暂停"
				}
				s.LogAction("auto pause", c.Name, "ok", reason)
				paused = append(paused, c.Name)
			}
		}
	}
	return paused, nil
}

func (s *Store) DeleteClient(name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM clients WHERE name=?`, name); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM traffic WHERE name=?`, name); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) RestoreClient(c *Client, tr *Traffic) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	en := 0
	if c.Enabled {
		en = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO clients(id,name,uuid,password,sub_token,guide_token,enabled,created_at,quota_bytes,expires_at,note,reset_day,last_reset_month,warned_80) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,0)`,
		c.ID, c.Name, c.UUID, c.Password, c.SubToken, c.GuideToken, en, c.CreatedAt, c.QuotaBytes, c.ExpiresAt, c.Note, c.ResetDay, c.LastResetMonth,
	); err != nil {
		_ = tx.Rollback()
		return err
	}
	if tr != nil {
		if _, err := tx.Exec(`INSERT INTO traffic(name,uplink,downlink,last_seen) VALUES (?,?,?,?)`,
			c.Name, tr.Uplink, tr.Downlink, tr.LastSeen); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RotateClientCredentials(name string) (*Credentials, *Credentials, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	var old Credentials
	err = tx.QueryRow(`SELECT uuid,password,sub_token,guide_token FROM clients WHERE name=?`, name).
		Scan(&old.UUID, &old.Password, &old.SubToken, &old.GuideToken)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return nil, nil, nil
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, nil, err
	}
	next := Credentials{
		UUID:       uuid.NewString(),
		Password:   randomURLSafe(24),
		SubToken:   NewSubToken(),
		GuideToken: NewSubToken(),
	}
	if _, err := tx.Exec(
		`UPDATE clients SET uuid=?,password=?,sub_token=?,guide_token=? WHERE name=?`,
		next.UUID, next.Password, next.SubToken, next.GuideToken, name,
	); err != nil {
		_ = tx.Rollback()
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return &old, &next, nil
}

func (s *Store) RestoreClientCredentials(name string, cred *Credentials) error {
	_, err := s.db.Exec(
		`UPDATE clients SET uuid=?,password=?,sub_token=?,guide_token=? WHERE name=?`,
		cred.UUID, cred.Password, cred.SubToken, cred.GuideToken, name,
	)
	return err
}

func (s *Store) RotateGuideToken(name string) (string, error) {
	tok := NewSubToken()
	res, err := s.db.Exec(`UPDATE clients SET guide_token=? WHERE name=?`, tok, name)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", nil
	}
	return tok, nil
}

// --- Traffic & Daily Trend ---

func (s *Store) AddTraffic(deltas map[string][2]int64) error {
	if len(deltas) == 0 {
		return nil
	}
	now := time.Now()
	stamp := now.Format(TimeLayout)
	day := now.Format(DateLayout)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
		INSERT INTO traffic(name,uplink,downlink,last_seen) VALUES (?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET
			uplink = uplink + excluded.uplink,
			downlink = downlink + excluded.downlink,
			last_seen = excluded.last_seen`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	var dayUp, dayDown int64
	for name, pair := range deltas {
		if pair[0] == 0 && pair[1] == 0 {
			continue
		}
		dayUp += pair[0]
		dayDown += pair[1]
		if _, err := stmt.Exec(name, pair[0], pair[1], stamp); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if dayUp > 0 || dayDown > 0 {
		if _, err := tx.Exec(`
			INSERT INTO daily_traffic(day,uplink,downlink) VALUES (?,?,?)
			ON CONFLICT(day) DO UPDATE SET
				uplink = uplink + excluded.uplink,
				downlink = downlink + excluded.downlink`,
			day, dayUp, dayDown,
		); err != nil {
			_ = tx.Rollback()
			return err
		}
		// Keep last 90 days of daily aggregates.
		cutoff := now.AddDate(0, 0, -90).Format(DateLayout)
		_, _ = tx.Exec(`DELETE FROM daily_traffic WHERE day < ?`, cutoff)
	}
	return tx.Commit()
}

// SetDailyTraffic seeds or updates a specific calendar day's total traffic (used by preview/tests).
func (s *Store) SetDailyTraffic(day string, up, down int64) error {
	_, err := s.db.Exec(`
		INSERT INTO daily_traffic(day,uplink,downlink) VALUES (?,?,?)
		ON CONFLICT(day) DO UPDATE SET uplink=excluded.uplink, downlink=excluded.downlink`,
		day, up, down,
	)
	return err
}

// RecentDailyTraffic returns the last N calendar days (oldest to newest), zero-filled for quiet days.
func (s *Store) RecentDailyTraffic(days int) []DailyTraffic {
	if days < 1 {
		days = 7
	}
	now := time.Now()
	start := now.AddDate(0, 0, -(days - 1))
	byDay := map[string]DailyTraffic{}
	rows, err := s.db.Query(`SELECT day, uplink, downlink FROM daily_traffic WHERE day >= ? ORDER BY day`, start.Format(DateLayout))
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var d DailyTraffic
			if err := rows.Scan(&d.Day, &d.Uplink, &d.Downlink); err == nil {
				byDay[d.Day] = d
			}
		}
	}
	out := make([]DailyTraffic, 0, days)
	for i := 0; i < days; i++ {
		dayStr := start.AddDate(0, 0, i).Format(DateLayout)
		if d, ok := byDay[dayStr]; ok {
			out = append(out, d)
		} else {
			out = append(out, DailyTraffic{Day: dayStr})
		}
	}
	return out
}

func (s *Store) AllTraffic() map[string]Traffic {
	out := map[string]Traffic{}
	rows, err := s.db.Query(`SELECT name,uplink,downlink,COALESCE(last_seen,'') FROM traffic`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var t Traffic
		if err := rows.Scan(&t.Name, &t.Uplink, &t.Downlink, &t.LastSeen); err == nil {
			out[t.Name] = t
		}
	}
	return out
}

// --- Admins, Audit Logs & Online Backup/Restore ---

func ValidateAdminPassword(pw string) ([]byte, error) {
	raw := []byte(pw)
	if len(raw) < MinAdminPasswordBytes || len(raw) > MaxAdminPasswordBytes {
		return nil, errors.New("管理密码必须为 8 到 72 个 UTF-8 字节")
	}
	return raw, nil
}

func hashPassword(pw string) (string, error) {
	raw, err := ValidateAdminPassword(pw)
	if err != nil {
		return "", err
	}
	hashed, err := bcrypt.GenerateFromPassword(raw, bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hashed), nil
}

func (s *Store) CreateAdmin(username, password string) error {
	hashed, err := hashPassword(password)
	if err != nil {
		return err
	}
	now := nowStamp()
	_, err = s.db.Exec(
		`INSERT INTO admins (username,password_hash,created_at,updated_at) VALUES (?,?,?,?)
		 ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash, updated_at=excluded.updated_at`,
		username, hashed, now, now,
	)
	return err
}

func (s *Store) AdminUsername() string {
	var u string
	_ = s.db.QueryRow(`SELECT username FROM admins ORDER BY id LIMIT 1`).Scan(&u)
	return u
}

func (s *Store) HasAdmin() bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM admins LIMIT 1`).Scan(&one) == nil
}

func (s *Store) VerifyAdmin(username, password string) bool {
	var hashed string
	if err := s.db.QueryRow(`SELECT password_hash FROM admins WHERE username=?`, username).Scan(&hashed); err != nil {
		return false
	}
	raw := []byte(password)
	if len(raw) > MaxAdminPasswordBytes {
		raw = raw[:MaxAdminPasswordBytes]
	}
	return bcrypt.CompareHashAndPassword([]byte(hashed), raw) == nil
}

func (s *Store) UpdateAdminCredentials(username, newUsername, newPassword string) error {
	now := nowStamp()
	if newPassword != "" {
		hashed, err := hashPassword(newPassword)
		if err != nil {
			return err
		}
		_, err = s.db.Exec(
			`UPDATE admins SET username=?, password_hash=?, updated_at=? WHERE username=?`,
			newUsername, hashed, now, username,
		)
		return err
	}
	_, err := s.db.Exec(`UPDATE admins SET username=?, updated_at=? WHERE username=?`, newUsername, now, username)
	return err
}

func (s *Store) LoginBlocked(ip string, windowSec, maxPerIP, maxGlobal int) bool {
	cutoff := time.Now().Add(-time.Duration(windowSec) * time.Second).Format(TimeLayout)
	var ipFails, totalFails int
	err := s.db.QueryRow(
		`SELECT COALESCE(SUM(CASE WHEN ip=? THEN 1 ELSE 0 END), 0), COUNT(*)
		 FROM login_logs WHERE success=0 AND created_at>=?`,
		ip, cutoff,
	).Scan(&ipFails, &totalFails)
	if err != nil {
		return false
	}
	return ipFails >= maxPerIP || totalFails >= maxGlobal
}

func (s *Store) RecordLogin(username, ip string, success bool) {
	ok := 0
	if success {
		ok = 1
	}
	_, _ = s.db.Exec(
		`INSERT INTO login_logs(username,ip,success,message,created_at) VALUES (?,?,?,?,?)`,
		username, ip, ok, "login", nowStamp(),
	)
	_, _ = s.db.Exec(`DELETE FROM login_logs WHERE id <= (SELECT MAX(id) - 500 FROM login_logs)`)
}

func (s *Store) LogAction(action, target, result, message string) {
	_, _ = s.db.Exec(
		`INSERT INTO operation_logs(action,target,result,message,created_at) VALUES (?,?,?,?,?)`,
		action, target, result, message, nowStamp(),
	)
	_, _ = s.db.Exec(`DELETE FROM operation_logs WHERE id <= (SELECT MAX(id) - 500 FROM operation_logs)`)
}

func (s *Store) ListOperationLogs(limit int) []OperationLog {
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.Query(`SELECT id,action,COALESCE(target,''),COALESCE(result,''),COALESCE(message,''),created_at FROM operation_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []OperationLog
	for rows.Next() {
		var l OperationLog
		if err := rows.Scan(&l.ID, &l.Action, &l.Target, &l.Result, &l.Message, &l.CreatedAt); err == nil {
			out = append(out, l)
		}
	}
	return out
}

func (s *Store) ListLoginLogs(limit int) []LoginLog {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id,COALESCE(username,''),COALESCE(ip,''),COALESCE(success,0),COALESCE(message,''),created_at FROM login_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []LoginLog
	for rows.Next() {
		var l LoginLog
		var ok int
		if err := rows.Scan(&l.ID, &l.Username, &l.IP, &ok, &l.Message, &l.CreatedAt); err == nil {
			l.Success = ok != 0
			out = append(out, l)
		}
	}
	return out
}

// BackupTo creates a consistent standalone SQLite snapshot using VACUUM INTO (safe in WAL mode).
func (s *Store) BackupTo(destPath string) error {
	_ = os.Remove(destPath)
	escaped := strings.ReplaceAll(filepath.ToSlash(destPath), "'", "''")
	_, err := s.db.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, escaped))
	return err
}

// ValidateBackupFile checks that candidate is a readable SQLite file with required NodePanel tables.
func ValidateBackupFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(raw) < 100 || string(raw[:16]) != "SQLite format 3\x00" {
		return errors.New("文件不是有效的 SQLite 备份数据库")
	}
	dsn := fmt.Sprintf("file:%s?mode=ro", filepath.ToSlash(path))
	testDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return errors.New("无法打开备份数据库")
	}
	defer testDB.Close()
	for _, tbl := range []string{"admins", "settings", "clients"} {
		var name string
		if err := testDB.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil {
			return fmt.Errorf("备份文件缺少必要数据表：%s", tbl)
		}
	}
	return nil
}

// RestoreFrom safely replaces the live database content from a validated backup file.
func (s *Store) RestoreFrom(backupPath string) error {
	if err := ValidateBackupFile(backupPath); err != nil {
		return err
	}
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		return err
	}
	_ = s.db.Close()
	// Remove stale WAL/SHM before replacing main database file.
	_ = os.Remove(s.dbPath + "-wal")
	_ = os.Remove(s.dbPath + "-shm")
	if err := os.WriteFile(s.dbPath, raw, 0o600); err != nil {
		return err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", filepath.ToSlash(s.dbPath))
	newDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	newDB.SetMaxOpenConns(1)
	s.db = newDB
	if err := s.init(); err != nil {
		return err
	}
	s.hardenPerms()
	return nil
}
