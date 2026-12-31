package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("record not found")

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sites (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'stopped',
			data TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS certificates (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, source TEXT NOT NULL,
			data TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

func (s *Store) ListSites() ([]Site, error) {
	rows, err := s.db.Query(`SELECT data FROM sites ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Site{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var site Site
		if err := json.Unmarshal([]byte(raw), &site); err != nil {
			return nil, err
		}
		site.Normalize()
		result = append(result, site)
	}
	return result, rows.Err()
}

func (s *Store) GetSite(id string) (*Site, error) {
	var raw string
	err := s.db.QueryRow(`SELECT data FROM sites WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var site Site
	if err := json.Unmarshal([]byte(raw), &site); err != nil {
		return nil, err
	}
	site.Normalize()
	return &site, nil
}

func (s *Store) SaveSite(site *Site) error {
	site.Normalize()
	raw, err := json.Marshal(site)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO sites (id,name,type,enabled,status,data,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,type=excluded.type,
		enabled=excluded.enabled,status=excluded.status,data=excluded.data,updated_at=excluded.updated_at`,
		site.ID, site.Name, site.Type, boolInt(site.Enabled), site.Status, string(raw),
		site.CreatedAt.Format(time.RFC3339Nano), site.UpdatedAt.Format(time.RFC3339Nano))
	return err
}

func (s *Store) DeleteSite(id string) error {
	_, err := s.db.Exec(`DELETE FROM sites WHERE id = ?`, id)
	return err
}

func (s *Store) ListCerts() ([]Certificate, error) {
	rows, err := s.db.Query(`SELECT data FROM certificates ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Certificate{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var cert Certificate
		if err := json.Unmarshal([]byte(raw), &cert); err != nil {
			return nil, err
		}
		cert.Normalize()
		result = append(result, cert)
	}
	return result, rows.Err()
}

func (s *Store) GetCert(id string) (*Certificate, error) {
	var raw string
	err := s.db.QueryRow(`SELECT data FROM certificates WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var cert Certificate
	if err := json.Unmarshal([]byte(raw), &cert); err != nil {
		return nil, err
	}
	cert.Normalize()
	return &cert, nil
}

func (s *Store) SaveCert(cert *Certificate) error {
	cert.Normalize()
	raw, err := json.Marshal(cert)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO certificates (id,name,source,data,created_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,source=excluded.source,data=excluded.data`,
		cert.ID, cert.Name, cert.Source, string(raw), cert.CreatedAt.Format(time.RFC3339Nano))
	return err
}

func (s *Store) DeleteCert(id string) error {
	_, err := s.db.Exec(`DELETE FROM certificates WHERE id = ?`, id)
	return err
}

func (s *Store) GetSetting(key, fallback string) string {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return fallback
	}
	return val
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key,value) VALUES (?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) AllSettings() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key,value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, rows.Err()
}

func (s *Store) GetUser(username string) (*User, error) {
	var u User
	err := s.db.QueryRow(`SELECT id,username,password_hash FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (s *Store) SaveUser(u *User) error {
	_, err := s.db.Exec(`INSERT INTO users (id,username,password_hash) VALUES (?,?,?)
		ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash`,
		u.ID, u.Username, u.PasswordHash)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
