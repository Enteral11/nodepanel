// Package store manages persistent SQLite state with 100% schema compatibility
// with NodePanel v1.x so existing deployments upgrade without data loss.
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
	"update_repo":               "",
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
}

// Client represents a VPN user account.
type Client struct {
	ID         int64
	Name       string
	UUID       string
	Password   string
	SubToken   string
	GuideToken string
	Enabled    bool
	CreatedAt  string
}

// Traffic stores accumulated bytes and last activity timestamp for a client.
type Traffic struct {
	Name     string
	Uplink   int64
	Downlink int64
	LastSeen string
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
	// Pure-Go modernc.org/sqlite with WAL and busy_timeout.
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
		created_at TEXT NOT NULL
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
	return s.migrateGuideTokens()
}

func (s *Store) migrateGuideTokens() error {
	rows, err := s.db.Query(`PRAGMA table_info(clients)`)
	if err != nil {
		return err
	}
	hasGuide := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil && name == "guide_token" {
			hasGuide = true
		}
	}
	_ = rows.Close()
	if !hasGuide {
		if _, err := s.db.Exec(`ALTER TABLE clients ADD COLUMN guide_token TEXT`); err != nil {
			return err
		}
	}
	ids := []int64{}
	r2, err := s.db.Query(`SELECT id FROM clients WHERE guide_token IS NULL OR guide_token = ''`)
	if err == nil {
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
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err != nil {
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

func scanClient(scanner interface{ Scan(...any) error }) (*Client, error) {
	var c Client
	var enabled int
	if err := scanner.Scan(&c.ID, &c.Name, &c.UUID, &c.Password, &c.SubToken, &c.GuideToken, &enabled, &c.CreatedAt); err != nil {
		return nil, err
	}
	c.Enabled = enabled != 0
	return &c, nil
}

func (s *Store) ListClients() ([]Client, error) {
	rows, err := s.db.Query(`SELECT id,name,uuid,password,sub_token,guide_token,enabled,created_at FROM clients ORDER BY id`)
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
	row := s.db.QueryRow(`SELECT id,name,uuid,password,sub_token,guide_token,enabled,created_at FROM clients WHERE name=?`, name)
	c, err := scanClient(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *Store) GetClientBySubToken(token string) (*Client, error) {
	row := s.db.QueryRow(`SELECT id,name,uuid,password,sub_token,guide_token,enabled,created_at FROM clients WHERE sub_token=?`, token)
	c, err := scanClient(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *Store) GetClientByGuideToken(token string) (*Client, error) {
	row := s.db.QueryRow(`SELECT id,name,uuid,password,sub_token,guide_token,enabled,created_at FROM clients WHERE guide_token=?`, token)
	c, err := scanClient(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (s *Store) AddClient(name string) (bool, error) {
	_, err := s.db.Exec(
		`INSERT INTO clients(name,uuid,password,sub_token,guide_token,enabled,created_at) VALUES (?,?,?,?,?,1,?)`,
		name, uuid.NewString(), randomURLSafe(16), NewSubToken(), NewSubToken(), nowStamp(),
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *Store) SetClientEnabled(name string, enabled bool) error {
	val := 0
	if enabled {
		val = 1
	}
	_, err := s.db.Exec(`UPDATE clients SET enabled=? WHERE name=?`, val, name)
	return err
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
		`INSERT INTO clients(id,name,uuid,password,sub_token,guide_token,enabled,created_at) VALUES (?,?,?,?,?,?,?,?)`,
		c.ID, c.Name, c.UUID, c.Password, c.SubToken, c.GuideToken, en, c.CreatedAt,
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

// --- Traffic ---

func (s *Store) AddTraffic(deltas map[string][2]int64) error {
	if len(deltas) == 0 {
		return nil
	}
	now := nowStamp()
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
	for name, pair := range deltas {
		if pair[0] == 0 && pair[1] == 0 {
			continue
		}
		if _, err := stmt.Exec(name, pair[0], pair[1], now); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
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

// --- Admins & Login Throttling ---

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
