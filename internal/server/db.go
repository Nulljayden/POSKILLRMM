package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE COLLATE NOCASE,
  display_name TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  password_hash TEXT NOT NULL DEFAULT '',
  totp_secret TEXT NOT NULL DEFAULT '',
  is_superadmin INTEGER NOT NULL DEFAULT 0,
  disabled INTEGER NOT NULL DEFAULT 0,
  auth_source TEXT NOT NULL DEFAULT 'local',
  external_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  last_login INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS user_groups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  description TEXT NOT NULL DEFAULT '',
  sso_mapping TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS user_group_members (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, group_id)
);
CREATE TABLE IF NOT EXISTS roles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  description TEXT NOT NULL DEFAULT '',
  permissions TEXT NOT NULL DEFAULT '[]',
  builtin INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS role_bindings (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  role_id INTEGER NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
  user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
  user_group_id INTEGER REFERENCES user_groups(id) ON DELETE CASCADE,
  scope_all INTEGER NOT NULL DEFAULT 1,
  device_group_ids TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS sessions (
  token_hash TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  csrf TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  ip TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  pending_2fa INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS api_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  last_used INTEGER NOT NULL DEFAULT 0,
  expires_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS device_groups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'custom',
  description TEXT NOT NULL DEFAULT '',
  parent_id INTEGER REFERENCES device_groups(id) ON DELETE SET NULL,
  policy TEXT NOT NULL DEFAULT '{}',
  color TEXT NOT NULL DEFAULT '',
  auto_kind TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS devices (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  hostname TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT 'host',
  os TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  platform_version TEXT NOT NULL DEFAULT '',
  arch TEXT NOT NULL DEFAULT '',
  agent_version TEXT NOT NULL DEFAULT '',
  features TEXT NOT NULL DEFAULT '[]',
  local_disabled TEXT NOT NULL DEFAULT '[]',
  parent_id TEXT REFERENCES devices(id) ON DELETE SET NULL,
  parent_auto INTEGER NOT NULL DEFAULT 0,
  secret_hash TEXT NOT NULL DEFAULT '',
  enrolled_at INTEGER NOT NULL,
  last_seen INTEGER NOT NULL DEFAULT 0,
  inventory TEXT NOT NULL DEFAULT '{}',
  latest TEXT NOT NULL DEFAULT '{}',
  notes TEXT NOT NULL DEFAULT '',
  tags TEXT NOT NULL DEFAULT '[]',
  transport TEXT NOT NULL DEFAULT '',
  ipmi_address TEXT NOT NULL DEFAULT '',
  ipmi_port INTEGER NOT NULL DEFAULT 0,
  ipmi_user TEXT NOT NULL DEFAULT '',
  ipmi_pass_enc TEXT NOT NULL DEFAULT '',
  ipmi_protocol TEXT NOT NULL DEFAULT 'auto',
  ipmi_proxy_id TEXT NOT NULL DEFAULT '',
  ipmi_state TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS device_group_members (
  device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  group_id INTEGER NOT NULL REFERENCES device_groups(id) ON DELETE CASCADE,
  PRIMARY KEY (device_id, group_id)
);
CREATE TABLE IF NOT EXISTS metrics (
  device_id TEXT NOT NULL,
  ts INTEGER NOT NULL,
  cpu REAL, mem REAL, swap REAL, disk REAL,
  net_rx REAL, net_tx REAL, disk_r REAL, disk_w REAL,
  load1 REAL, procs INTEGER, temp REAL
);
CREATE INDEX IF NOT EXISTS metrics_dev_ts ON metrics(device_id, ts);
CREATE TABLE IF NOT EXISTS speedtests (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id TEXT NOT NULL,
  ts INTEGER NOT NULL,
  down REAL, up REAL, latency REAL, jitter REAL,
  provider TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS speed_dev_ts ON speedtests(device_id, ts);
CREATE TABLE IF NOT EXISTS scripts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  category TEXT NOT NULL DEFAULT '',
  language TEXT NOT NULL,
  content TEXT NOT NULL,
  timeout INTEGER NOT NULL DEFAULT 300,
  os_filter TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS jobs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  script_id INTEGER,
  language TEXT NOT NULL,
  content TEXT NOT NULL,
  args TEXT NOT NULL DEFAULT '[]',
  timeout INTEGER NOT NULL DEFAULT 300,
  trigger TEXT NOT NULL DEFAULT 'manual',
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS job_results (
  job_id INTEGER NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
  device_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  exit_code INTEGER,
  stdout TEXT NOT NULL DEFAULT '',
  stderr TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (job_id, device_id)
);
CREATE INDEX IF NOT EXISTS jr_dev ON job_results(device_id, status);
CREATE TABLE IF NOT EXISTS schedules (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  action TEXT NOT NULL DEFAULT 'script',
  script_id INTEGER,
  params TEXT NOT NULL DEFAULT '{}',
  cron TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '{}',
  enabled INTEGER NOT NULL DEFAULT 1,
  last_run INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS alert_rules (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  metric TEXT NOT NULL,
  op TEXT NOT NULL DEFAULT '>',
  threshold REAL NOT NULL DEFAULT 0,
  duration INTEGER NOT NULL DEFAULT 300,
  severity TEXT NOT NULL DEFAULT 'warning',
  target TEXT NOT NULL DEFAULT '{}',
  enabled INTEGER NOT NULL DEFAULT 1,
  notify INTEGER NOT NULL DEFAULT 1,
  script_id INTEGER
);
CREATE TABLE IF NOT EXISTS alerts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  rule_id INTEGER,
  device_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'open',
  severity TEXT NOT NULL DEFAULT 'warning',
  message TEXT NOT NULL,
  value REAL,
  opened_at INTEGER NOT NULL,
  resolved_at INTEGER NOT NULL DEFAULT 0,
  acked_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS alerts_status ON alerts(status, device_id);
CREATE TABLE IF NOT EXISTS enroll_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  token TEXT NOT NULL UNIQUE,
  group_ids TEXT NOT NULL DEFAULT '[]',
  features TEXT NOT NULL DEFAULT '[]',
  transport TEXT NOT NULL DEFAULT 'auto',
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL DEFAULT 0,
  max_uses INTEGER NOT NULL DEFAULT 0,
  uses INTEGER NOT NULL DEFAULT 0,
  revoked INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS web_services (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  scheme TEXT NOT NULL DEFAULT 'http',
  host TEXT NOT NULL DEFAULT '127.0.0.1',
  port INTEGER NOT NULL,
  path TEXT NOT NULL DEFAULT '/',
  local_port INTEGER NOT NULL UNIQUE,
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts INTEGER NOT NULL,
  user_id INTEGER,
  username TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  details TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_ts ON audit(ts);
`

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	// additive migrations for existing databases
	for _, m := range []string{
		`ALTER TABLE devices ADD COLUMN vnc_port INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE devices ADD COLUMN vnc_pass_enc TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE devices ADD COLUMN pending_apps TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE enroll_tokens ADD COLUMN apps TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE devices ADD COLUMN vdesk_port INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE alert_rules ADD COLUMN emails TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE alert_rules ADD COLUMN email_groups TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE users ADD COLUMN alert_email INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN alert_min_severity TEXT NOT NULL DEFAULT 'warning'`,
		`ALTER TABLE devices ADD COLUMN vdesk_pass_enc TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	return db, nil
}

func now() int64 { return time.Now().Unix() }

func jsonStr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func (s *Server) getSetting(key string, v any) bool {
	var raw string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&raw); err != nil {
		return false
	}
	return json.Unmarshal([]byte(raw), v) == nil
}

func (s *Server) setSetting(key string, v any) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, jsonStr(v))
	return err
}
