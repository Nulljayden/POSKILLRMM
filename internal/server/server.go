package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var webFS embed.FS

const Version = "1.1.0"

// BuildID is a short hash of the running server binary (includes the embedded
// web UI), shown in the UI so you can tell whether a rebuild took effect.
var BuildID = func() string {
	exe, err := os.Executable()
	if err != nil {
		return "dev"
	}
	f, err := os.Open(exe)
	if err != nil {
		return "dev"
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))[:8]
}()

type Server struct {
	cfg        *Config
	db         *sql.DB
	key        []byte
	certPin    string
	acme       *autocert.Manager
	hub        *Hub
	pcache     principalCache
	groupCache atomic.Value
	events     *EventBus
	alerts     *alertEngine
	sched      *scheduler
	builder    *builder
	limiter    *loginLimiter
	oidc       *oidcManager
}

func Run(cfg *Config) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	db, err := openDB(filepath.Join(cfg.DataDir, "rmm.db"))
	if err != nil {
		return err
	}
	key, err := loadKey(cfg.DataDir)
	if err != nil {
		return err
	}
	s := &Server{cfg: cfg, db: db, key: key, limiter: newLoginLimiter()}
	s.pcache.m = map[int64]*Principal{}
	s.events = newEventBus(s)
	s.hub = newHub(s)
	s.alerts = newAlertEngine(s)
	s.builder = newBuilder(s)
	s.oidc = newOIDCManager(s)
	if err := s.seedRBAC(); err != nil {
		return err
	}
	if err := s.seedDefaults(); err != nil {
		return err
	}
	if err := s.ensureAdmin(); err != nil {
		return err
	}
	tlsCfg, err := s.setupTLS()
	if err != nil {
		return err
	}
	if s.cfg.PublicURL == "" {
		host, _ := os.Hostname()
		port := ""
		if _, p, err := net.SplitHostPort(cfg.Listen); err == nil && p != "443" && cfg.TLSMode != "proxy" {
			port = ":" + p
		}
		s.cfg.PublicURL = "https://" + host + port
		log.Printf("RMM_PUBLIC_URL not set, assuming %s (set it so agents can reach the server!)", s.cfg.PublicURL)
	}
	s.sched = newScheduler(s)
	s.sched.start()
	go s.housekeeping()
	go s.alerts.offlineLoop()
	go s.bmcPollLoop()

	handler := s.webHostDispatch(s.securityHeaders(s.routes()))
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 20 * time.Second,
		IdleTimeout:       180 * time.Second,
		ErrorLog:          log.New(&filteredLog{}, "", 0),
	}
	if cfg.HTTPRedirect != "" && tlsCfg != nil {
		go func() {
			r := &http.Server{Addr: cfg.HTTPRedirect, Handler: redirectHandler(s.acme, s.httpsTargetFor), ReadHeaderTimeout: 10 * time.Second}
			if err := r.ListenAndServe(); err != nil {
				log.Printf("http redirect listener: %v", err)
			}
		}()
	}
	log.Printf("PoskillRMM server %s (build %s) listening on %s (TLS mode: %s) — public URL %s", Version, BuildID, cfg.Listen, cfg.TLSMode, cfg.PublicURL)
	if s.certPin != "" {
		log.Printf("self-signed certificate (used for LAN/IP access) SHA-256 fingerprint, pinned by agents: %s", s.certPin)
	}
	if len(cfg.LocalURLs) > 0 {
		log.Printf("agent fallback / LAN addresses: %v", cfg.LocalURLs)
	}
	if tlsCfg == nil {
		log.Printf("WARNING: TLS mode 'proxy' — serving plain HTTP; terminate HTTPS on your reverse proxy")
		return srv.ListenAndServe()
	}
	if cfg.WebListen != "" {
		go func() {
			ws := &http.Server{Addr: cfg.WebListen, Handler: http.HandlerFunc(s.handleWebProxy), TLSConfig: tlsCfg, ReadHeaderTimeout: 20 * time.Second, ErrorLog: log.New(&filteredLog{}, "", 0)}
			wl, err := net.Listen("tcp", cfg.WebListen)
			if err != nil {
				log.Printf("web proxy listener: %v", err)
				return
			}
			log.Printf("web-page proxy listening on %s (%v)", cfg.WebListen, cfg.WebURLs)
			ws.Serve(tls.NewListener(wl, tlsCfg))
		}()
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	return srv.Serve(tls.NewListener(ln, tlsCfg))
}

// filteredLog hides noisy TLS handshake errors from scanners.
type filteredLog struct{}

func (filteredLog) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "TLS handshake error") {
		return len(p), nil
	}
	return os.Stderr.Write(p)
}

func (s *Server) seedDefaults() error {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM device_groups`).Scan(&n)
	if n == 0 {
		for _, g := range []struct{ name, kind, color string }{
			{"IPMI / BMC", "bmc", "#d97706"},
			{"Host OS", "host", "#2563eb"},
			{"Virtual Machines", "vm", "#7c3aed"},
			{"Containers", "container", "#059669"},
		} {
			if _, err := s.db.Exec(`INSERT INTO device_groups(name,kind,color,auto_kind,policy) VALUES(?,?,?,?,'{}')`, g.name, g.kind, g.color, g.kind); err != nil {
				return err
			}
		}
	}
	var pol map[string]any
	if !s.getSetting("policy_default", &pol) {
		feats := map[string]bool{}
		for _, f := range []string{"metrics", "terminal", "files", "software", "scripts", "backstage", "speedtest", "ipmi", "tunnel", "virt", "update"} {
			feats[f] = true
		}
		s.setSetting("policy_default", map[string]any{
			"features": feats, "metrics_interval": 15, "inventory_interval": 3600,
			"transport": "auto", "speedtest_provider": "auto", "speedtest_interval_hours": 0,
		})
	}
	var ret map[string]any
	if !s.getSetting("retention", &ret) {
		s.setSetting("retention", map[string]int{"metrics_days": 30, "jobs_days": 90, "audit_days": 365, "alerts_days": 180, "speedtest_days": 365})
	}
	var gen map[string]any
	if !s.getSetting("general", &gen) {
		s.setSetting("general", map[string]any{"local_login": true, "session_hours": 12, "require_2fa": false, "site_name": "PoskillRMM"})
	}
	return nil
}

func (s *Server) ensureAdmin() error {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if n > 0 {
		return nil
	}
	pass := s.cfg.AdminPass
	if pass == "" {
		pass = randToken(12)
		log.Printf("============================================================")
		log.Printf(" Initial admin user: %s   password: %s", s.cfg.AdminUser, pass)
		log.Printf(" Change it after first login (Profile → Password).")
		log.Printf("============================================================")
		os.WriteFile(filepath.Join(s.cfg.DataDir, "initial-admin-password.txt"), []byte(pass+"\n"), 0o600)
	}
	h, _ := bcrypt.GenerateFromPassword([]byte(pass), 12)
	_, err := s.db.Exec(`INSERT INTO users(username,display_name,password_hash,is_superadmin,created_at) VALUES(?,?,?,1,?)`, s.cfg.AdminUser, "Administrator", string(h), now())
	return err
}

func (s *Server) securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Strict-Transport-Security", "max-age=31536000")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/agent/") {
			hd.Set("X-Frame-Options", "DENY")
			hd.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' wss: https:; frame-ancestors 'none'; base-uri 'self'; form-action 'self' https:")
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	// ---- agent endpoints (device-authenticated) ----
	mux.HandleFunc("POST /agent/enroll", s.handleEnroll)
	mux.HandleFunc("GET /agent/ws", s.handleAgentWS)
	mux.HandleFunc("POST /agent/poll/hello", s.handlePollHello)
	mux.HandleFunc("GET /agent/poll", s.handlePoll)
	mux.HandleFunc("POST /agent/poll/push", s.handlePollPush)
	mux.HandleFunc("GET /agent/stream", s.handleAgentStreamWS)
	mux.HandleFunc("GET /agent/stream/down", s.handleAgentStreamDown)
	mux.HandleFunc("POST /agent/stream/up", s.handleAgentStreamUp)
	mux.HandleFunc("GET /agent/speedtest/down", s.handleSpeedDown)
	mux.HandleFunc("POST /agent/speedtest/up", s.handleSpeedUp)
	mux.HandleFunc("GET /agent/update/binary", s.handleAgentUpdateBinary)

	// ---- public install endpoints (authorised by enrollment token) ----
	mux.HandleFunc("GET /install/{token}/{script}", s.handleInstallScript)
	mux.HandleFunc("GET /dl/{token}/{os}/{arch}", s.handleTokenDownload)

	// ---- auth ----
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/2fa", s.handleLogin2FA)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/providers", s.handleAuthProviders)
	mux.HandleFunc("GET /api/auth/sso/{id}/start", s.handleSSOStart)
	mux.HandleFunc("GET /api/auth/sso/{id}/callback", s.handleSSOCallback)
	mux.HandleFunc("GET /api/me", s.api("", s.handleMe))
	mux.HandleFunc("POST /api/me/password", s.api("", s.handleChangePassword))
	mux.HandleFunc("POST /api/me/2fa/setup", s.api("", s.handle2FASetup))
	mux.HandleFunc("POST /api/me/2fa/enable", s.api("", s.handle2FAEnable))
	mux.HandleFunc("POST /api/me/2fa/disable", s.api("", s.handle2FADisable))
	mux.HandleFunc("GET /api/me/tokens", s.api("", s.handleListTokens))
	mux.HandleFunc("POST /api/me/tokens", s.api("", s.handleCreateToken))
	mux.HandleFunc("DELETE /api/me/tokens/{id}", s.api("", s.handleDeleteToken))
	mux.HandleFunc("GET /api/me/sessions", s.api("", s.handleMySessions))
	mux.HandleFunc("GET /api/events", s.handleEventsWS)

	// ---- meta ----
	mux.HandleFunc("GET /api/meta", s.api("", s.handleMeta))
	mux.HandleFunc("GET /api/dashboard", s.api("", s.handleDashboard))
	mux.HandleFunc("GET /api/tasks/{id}", s.api("", s.handleGetTask))

	// ---- devices ----
	mux.HandleFunc("GET /api/devices", s.api("", s.handleListDevices))
	mux.HandleFunc("POST /api/devices/bmc", s.api("", s.handleCreateBMC))
	mux.HandleFunc("GET /api/devices/{id}", s.api("", s.handleGetDevice))
	mux.HandleFunc("PATCH /api/devices/{id}", s.api("", s.handleUpdateDevice))
	mux.HandleFunc("DELETE /api/devices/{id}", s.api("", s.handleDeleteDevice))
	mux.HandleFunc("GET /api/devices/{id}/metrics", s.api("", s.handleDeviceMetrics))
	mux.HandleFunc("GET /api/devices/{id}/speedtests", s.api("", s.handleDeviceSpeedtests))
	mux.HandleFunc("POST /api/devices/{id}/speedtest", s.api("", s.handleRunSpeedtest))
	mux.HandleFunc("POST /api/devices/{id}/rpc/{method}", s.api("", s.handleDeviceRPC))
	mux.HandleFunc("POST /api/devices/{id}/agent/{action}", s.api("", s.handleAgentAction))
	mux.HandleFunc("GET /api/devices/{id}/terminal", s.handleTerminalWS)
	mux.HandleFunc("GET /api/devices/{id}/tunnel", s.handleTunnelWS)
	mux.HandleFunc("GET /api/devices/{id}/files/download", s.api("", s.handleFileDownload))
	mux.HandleFunc("POST /api/devices/{id}/files/upload", s.api("", s.handleFileUpload))
	mux.HandleFunc("POST /api/devices/{id}/ipmi/{op}", s.api("", s.handleIPMI))
	mux.HandleFunc("GET /api/devices/{id}/ipmi/sol", s.handleSOLWS)
	mux.HandleFunc("GET /api/devices/{id}/jobs", s.api("", s.handleDeviceJobs))
	mux.HandleFunc("POST /api/devices/{id}/apps/{app}", s.api("", s.handleAppInstall))
	mux.HandleFunc("GET /api/devices/{id}/vnc", s.api("", s.handleVNCInfo))
	mux.HandleFunc("GET /api/web-services", s.api("", s.handleListWeb))
	mux.HandleFunc("GET /api/devices/{id}/web-services", s.api("", s.handleListWeb))
	mux.HandleFunc("POST /api/devices/{id}/web-services", s.api("", s.handleSaveWeb))
	mux.HandleFunc("PUT /api/web-services/{wid}", s.api("", s.handleSaveWeb))
	mux.HandleFunc("DELETE /api/web-services/{wid}", s.api("", s.handleDeleteWeb))
	mux.HandleFunc("POST /api/web-services/{wid}/open", s.api("", s.handleOpenWeb))
	mux.HandleFunc("GET /api/connector", s.api("", s.handleConnectorDownload))
	mux.HandleFunc("DELETE /api/devices/{id}/apps/{app}", s.api("", s.handleAppRemove))
	mux.HandleFunc("POST /api/devices/bulk", s.api("", s.handleBulkDevices))

	// ---- device groups ----
	mux.HandleFunc("GET /api/groups", s.api("", s.handleListGroups))
	mux.HandleFunc("POST /api/groups", s.api("groups.manage", s.handleCreateGroup))
	mux.HandleFunc("PATCH /api/groups/{id}", s.api("groups.manage", s.handleUpdateGroup))
	mux.HandleFunc("DELETE /api/groups/{id}", s.api("groups.manage", s.handleDeleteGroup))
	mux.HandleFunc("GET /api/policy/default", s.api("", s.handleGetDefaultPolicy))
	mux.HandleFunc("PUT /api/policy/default", s.api("groups.manage", s.handlePutDefaultPolicy))

	// ---- automation ----
	mux.HandleFunc("GET /api/scripts", s.api("scripts.view", s.handleListScripts))
	mux.HandleFunc("POST /api/scripts", s.api("scripts.edit", s.handleSaveScript))
	mux.HandleFunc("PUT /api/scripts/{id}", s.api("scripts.edit", s.handleSaveScript))
	mux.HandleFunc("DELETE /api/scripts/{id}", s.api("scripts.edit", s.handleDeleteScript))
	mux.HandleFunc("GET /api/jobs", s.api("", s.handleListJobs))
	mux.HandleFunc("POST /api/jobs", s.api("", s.handleCreateJob))
	mux.HandleFunc("GET /api/jobs/{id}", s.api("", s.handleGetJob))
	mux.HandleFunc("GET /api/schedules", s.api("automation.view", s.handleListSchedules))
	mux.HandleFunc("POST /api/schedules", s.api("automation.manage", s.handleSaveSchedule))
	mux.HandleFunc("PUT /api/schedules/{id}", s.api("automation.manage", s.handleSaveSchedule))
	mux.HandleFunc("DELETE /api/schedules/{id}", s.api("automation.manage", s.handleDeleteSchedule))
	mux.HandleFunc("POST /api/schedules/{id}/run", s.api("automation.manage", s.handleRunSchedule))

	// ---- alerts ----
	mux.HandleFunc("GET /api/alerts", s.api("", s.handleListAlerts))
	mux.HandleFunc("POST /api/alerts/{id}/{action}", s.api("", s.handleAlertAction))
	mux.HandleFunc("GET /api/alert-rules", s.api("alerts.view", s.handleListRules))
	mux.HandleFunc("POST /api/alert-rules", s.api("alerts.manage", s.handleSaveRule))
	mux.HandleFunc("PUT /api/alert-rules/{id}", s.api("alerts.manage", s.handleSaveRule))
	mux.HandleFunc("DELETE /api/alert-rules/{id}", s.api("alerts.manage", s.handleDeleteRule))

	// ---- agent deployment ----
	mux.HandleFunc("GET /api/enroll-tokens", s.api("agent.deploy", s.handleListEnrollTokens))
	mux.HandleFunc("POST /api/enroll-tokens", s.api("agent.deploy", s.handleCreateEnrollToken))
	mux.HandleFunc("DELETE /api/enroll-tokens/{id}", s.api("agent.deploy", s.handleRevokeEnrollToken))
	mux.HandleFunc("GET /api/agent/build", s.api("agent.deploy", s.handleBuildDownload))
	mux.HandleFunc("GET /api/agent/builder", s.api("agent.deploy", s.handleBuilderInfo))

	// ---- administration ----
	mux.HandleFunc("GET /api/users", s.api("users.view", s.handleListUsers))
	mux.HandleFunc("POST /api/users", s.api("users.manage", s.handleSaveUser))
	mux.HandleFunc("PUT /api/users/{id}", s.api("users.manage", s.handleSaveUser))
	mux.HandleFunc("DELETE /api/users/{id}", s.api("users.manage", s.handleDeleteUser))
	mux.HandleFunc("POST /api/users/{id}/reset-2fa", s.api("users.manage", s.handleReset2FA))
	mux.HandleFunc("GET /api/user-groups", s.api("users.view", s.handleListUserGroups))
	mux.HandleFunc("POST /api/user-groups", s.api("users.manage", s.handleSaveUserGroup))
	mux.HandleFunc("PUT /api/user-groups/{id}", s.api("users.manage", s.handleSaveUserGroup))
	mux.HandleFunc("DELETE /api/user-groups/{id}", s.api("users.manage", s.handleDeleteUserGroup))
	mux.HandleFunc("GET /api/roles", s.api("users.view", s.handleListRoles))
	mux.HandleFunc("POST /api/roles", s.api("roles.manage", s.handleSaveRole))
	mux.HandleFunc("PUT /api/roles/{id}", s.api("roles.manage", s.handleSaveRole))
	mux.HandleFunc("DELETE /api/roles/{id}", s.api("roles.manage", s.handleDeleteRole))
	mux.HandleFunc("GET /api/bindings", s.api("users.view", s.handleListBindings))
	mux.HandleFunc("POST /api/bindings", s.api("roles.manage", s.handleCreateBinding))
	mux.HandleFunc("DELETE /api/bindings/{id}", s.api("roles.manage", s.handleDeleteBinding))
	mux.HandleFunc("GET /api/settings/{key}", s.api("", s.handleGetSettings))
	mux.HandleFunc("PUT /api/settings/{key}", s.api("", s.handlePutSettings))
	mux.HandleFunc("POST /api/settings/sso/test", s.api("sso.manage", s.handleSSOTest))
	mux.HandleFunc("POST /api/settings/notifications/test-email", s.api("", s.handleTestEmail))
	mux.HandleFunc("POST /api/me/alert-email", s.api("", s.handleMyAlertEmail))
	mux.HandleFunc("POST /api/settings/notifications/test", s.api("settings.manage", s.handleTestNotify))
	mux.HandleFunc("GET /api/audit", s.api("audit.view", s.handleAudit))

	// ---- web UI ----
	sub, _ := fs.Sub(webFS, "web")
	files := http.FileServer(http.FS(sub))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/agent/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/" && !strings.Contains(r.URL.Path, ".") {
			r.URL.Path = "/"
		}
		if strings.HasPrefix(r.URL.Path, "/vendor/") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	return mux
}

// ---------- helpers ----------

type apiErr struct {
	code int
	msg  string
}

func (e apiErr) Error() string { return e.msg }

func errStatus(code int, f string, a ...any) error { return apiErr{code, fmt.Sprintf(f, a...)} }

var errForbidden = apiErr{403, "permission denied"}
var errNotFound = apiErr{404, "not found"}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := 500
	var ae apiErr
	if errors.As(err, &ae) {
		code = ae.code
	} else if errors.Is(err, sql.ErrNoRows) {
		code = 404
		err = errNotFound
	} else if errors.Is(err, context.DeadlineExceeded) {
		code = 408
		err = errors.New("timed out waiting for the device")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8<<20))
	if err := dec.Decode(v); err != nil {
		return errStatus(400, "invalid JSON: %v", err)
	}
	return nil
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy && s.fromTrustedProxy(r) {
		if cf := r.Header.Get("CF-Connecting-IP"); cf != "" { // Cloudflare Tunnel
			return cf
		}
		if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
			return strings.TrimSpace(strings.Split(xf, ",")[0])
		}
		if xr := r.Header.Get("X-Real-IP"); xr != "" {
			return xr
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// fromTrustedProxy: the direct peer is your reverse proxy / cloudflared, so its forwarded-IP headers count.
// Anyone else could put any address in CF-Connecting-IP / X-Forwarded-For to dodge the login lockout.
func (s *Server) fromTrustedProxy(r *http.Request) bool {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		h = r.RemoteAddr
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	for _, n := range s.cfg.TrustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) audit(r *http.Request, p *Principal, action, target string, details any) {
	var uid any
	name := "system"
	if p != nil {
		uid, name = p.UserID, p.Username
	}
	d := ""
	switch v := details.(type) {
	case nil:
	case string:
		d = v
	default:
		d = jsonStr(v)
	}
	if len(d) > 4000 {
		d = d[:4000]
	}
	ip := ""
	if r != nil {
		ip = s.clientIP(r)
	}
	s.db.Exec(`INSERT INTO audit(ts,user_id,username,action,target,details,ip) VALUES(?,?,?,?,?,?,?)`, now(), uid, name, action, target, d, ip)
}

func (s *Server) housekeeping() {
	for {
		var ret struct {
			Metrics   int `json:"metrics_days"`
			Jobs      int `json:"jobs_days"`
			Audit     int `json:"audit_days"`
			Alerts    int `json:"alerts_days"`
			Speedtest int `json:"speedtest_days"`
		}
		s.getSetting("retention", &ret)
		day := int64(86400)
		if ret.Metrics > 0 {
			s.db.Exec(`DELETE FROM metrics WHERE ts < ?`, now()-int64(ret.Metrics)*day)
		}
		if ret.Jobs > 0 {
			s.db.Exec(`DELETE FROM jobs WHERE created_at < ?`, now()-int64(ret.Jobs)*day)
		}
		if ret.Audit > 0 {
			s.db.Exec(`DELETE FROM audit WHERE ts < ?`, now()-int64(ret.Audit)*day)
		}
		if ret.Alerts > 0 {
			s.db.Exec(`DELETE FROM alerts WHERE status='resolved' AND resolved_at < ?`, now()-int64(ret.Alerts)*day)
		}
		if ret.Speedtest > 0 {
			s.db.Exec(`DELETE FROM speedtests WHERE ts < ?`, now()-int64(ret.Speedtest)*day)
		}
		s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now())
		s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		time.Sleep(6 * time.Hour)
	}
}
