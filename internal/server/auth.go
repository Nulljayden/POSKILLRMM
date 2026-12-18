package server

import (
	"crypto/hmac"
	"crypto/sha1"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookie = "rmm_session"

type handlerFn func(w http.ResponseWriter, r *http.Request, p *Principal) error

type authInfo struct {
	userID   int64
	csrf     string
	viaToken bool
	pending  bool
}

// authenticate resolves a session cookie or API token.
func (s *Server) authenticate(r *http.Request) (*authInfo, error) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		tok := strings.TrimPrefix(h, "Bearer ")
		var uid, exp int64
		var id int64
		err := s.db.QueryRow(`SELECT id,user_id,expires_at FROM api_tokens WHERE token_hash=?`, sha256Hex(tok)).Scan(&id, &uid, &exp)
		if err != nil || (exp > 0 && exp < now()) {
			return nil, errStatus(401, "invalid API token")
		}
		s.db.Exec(`UPDATE api_tokens SET last_used=? WHERE id=?`, now(), id)
		return &authInfo{userID: uid, viaToken: true}, nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, errStatus(401, "not logged in")
	}
	ai := &authInfo{}
	var exp int64
	var pending int
	err = s.db.QueryRow(`SELECT user_id,csrf,expires_at,pending_2fa FROM sessions WHERE token_hash=?`, sha256Hex(c.Value)).Scan(&ai.userID, &ai.csrf, &exp, &pending)
	if err != nil || exp < now() {
		return nil, errStatus(401, "session expired")
	}
	ai.pending = pending == 1
	return ai, nil
}

// api wraps an authenticated JSON endpoint; perm (if set) is a global permission.
func (s *Server) api(perm string, h handlerFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ai, err := s.authenticate(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		if ai.pending {
			writeErr(w, errStatus(401, "two-factor authentication required"))
			return
		}
		if !ai.viaToken && r.Method != "GET" && r.Method != "HEAD" {
			if r.Header.Get("X-CSRF-Token") != ai.csrf || ai.csrf == "" {
				writeErr(w, errStatus(403, "CSRF token missing or invalid"))
				return
			}
		}
		p, err := s.loadPrincipal(ai.userID)
		if err != nil {
			writeErr(w, errStatus(401, "account disabled"))
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/me") && s.mustSetup2FA(p.UserID) {
			writeErr(w, errStatus(403, "two-factor authentication must be set up first (Profile)"))
			return
		}
		if perm != "" && !p.Can(perm) {
			writeErr(w, errForbidden)
			return
		}
		if err := h(w, r, p); err != nil {
			writeErr(w, err)
		}
	}
}

// wsAuth authenticates a WebSocket upgrade request (cookie + same-origin, or bearer token).
func (s *Server) wsAuth(r *http.Request) (*Principal, error) {
	ai, err := s.authenticate(r)
	if err != nil {
		return nil, err
	}
	if ai.pending {
		return nil, errStatus(401, "2FA required")
	}
	if !ai.viaToken && !s.sameOrigin(r) {
		return nil, errStatus(403, "cross-origin request refused")
	}
	return s.loadPrincipal(ai.userID)
}

func (s *Server) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *Server) mustSetup2FA(uid int64) bool {
	var g struct {
		Require bool `json:"require_2fa"`
	}
	s.getSetting("general", &g)
	if !g.Require {
		return false
	}
	var secret, src string
	s.db.QueryRow(`SELECT totp_secret, auth_source FROM users WHERE id=?`, uid).Scan(&secret, &src)
	return secret == "" && src == "local"
}

func (s *Server) sessionHours() int {
	var g struct {
		Hours int `json:"session_hours"`
	}
	s.getSetting("general", &g)
	if g.Hours <= 0 {
		g.Hours = 12
	}
	return g.Hours
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request, uid int64, pending bool) {
	tok := randToken(32)
	exp := time.Now().Add(time.Duration(s.sessionHours()) * time.Hour)
	if pending {
		exp = time.Now().Add(5 * time.Minute)
	}
	p := 0
	if pending {
		p = 1
	}
	s.db.Exec(`INSERT INTO sessions(token_hash,user_id,csrf,created_at,expires_at,ip,user_agent,pending_2fa) VALUES(?,?,?,?,?,?,?,?)`,
		sha256Hex(tok), uid, randToken(24), now(), exp.Unix(), s.clientIP(r), r.UserAgent(), p)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Expires: exp})
	if !pending {
		s.db.Exec(`UPDATE users SET last_login=? WHERE id=?`, now(), uid)
	}
}

// ---------- login rate limiting ----------

type loginLimiter struct {
	mu   sync.Mutex
	fail map[string][]time.Time
}

func newLoginLimiter() *loginLimiter { return &loginLimiter{fail: map[string][]time.Time{}} }

func (l *loginLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	var keep []time.Time
	for _, t := range l.fail[key] {
		if time.Since(t) < 15*time.Minute {
			keep = append(keep, t)
		}
	}
	l.fail[key] = keep
	return len(keep) >= 10
}

func (l *loginLimiter) failed(key string) {
	l.mu.Lock()
	l.fail[key] = append(l.fail[key], time.Now())
	l.mu.Unlock()
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct{ Username, Password string }
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	var g struct {
		Local bool `json:"local_login"`
	}
	g.Local = true
	s.getSetting("general", &g)
	key := s.clientIP(r) + "|" + strings.ToLower(req.Username)
	// Also count per username alone: rotating IPs (VPNs, spoofed headers) must not give unlimited guesses.
	userKey := "user|" + strings.ToLower(req.Username)
	if s.limiter.blocked(key) || s.limiter.blocked(s.clientIP(r)) || s.limiter.blocked(userKey) {
		writeErr(w, errStatus(429, "too many failed attempts, try again later"))
		return
	}
	var uid int64
	var hash, totp, src string
	var disabled, super int
	err := s.db.QueryRow(`SELECT id,password_hash,totp_secret,disabled,is_superadmin,auth_source FROM users WHERE username=?`, req.Username).Scan(&uid, &hash, &totp, &disabled, &super, &src)
	if err != nil || hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil {
		if err != nil {
			bcrypt.CompareHashAndPassword([]byte("$2a$12$0000000000000000000000000000000000000000000000000000."), []byte(req.Password))
		}
		s.limiter.failed(key)
		s.limiter.failed(s.clientIP(r))
		s.limiter.failed(userKey)
		s.audit(r, nil, "login.failed", req.Username, nil)
		writeErr(w, errStatus(401, "invalid username or password"))
		return
	}
	if disabled == 1 {
		writeErr(w, errStatus(403, "account disabled"))
		return
	}
	// SSO accounts sign in through SSO only, so disabling them in the identity provider really locks them out.
	// (Break-glass superadmin access needs a separate local account.)
	if src != "" && src != "local" {
		s.audit(r, nil, "login.blocked_sso_account", req.Username, nil)
		writeErr(w, errStatus(403, "this account signs in with single sign-on"))
		return
	}
	// Superadmins can always log in locally (break-glass when SSO is down).
	if !g.Local && super != 1 {
		writeErr(w, errStatus(403, "local login is disabled; use single sign-on"))
		return
	}
	if totp != "" {
		s.createSession(w, r, uid, true)
		writeJSON(w, map[string]bool{"need_2fa": true})
		return
	}
	s.createSession(w, r, uid, false)
	s.audit(r, &Principal{UserID: uid, Username: req.Username}, "login", req.Username, nil)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleLogin2FA(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		writeErr(w, errStatus(401, "no pending login"))
		return
	}
	var req struct{ Code string }
	readJSON(r, &req)
	var uid, exp int64
	var pending int
	if err := s.db.QueryRow(`SELECT user_id,expires_at,pending_2fa FROM sessions WHERE token_hash=?`, sha256Hex(c.Value)).Scan(&uid, &exp, &pending); err != nil || pending != 1 || exp < now() {
		writeErr(w, errStatus(401, "no pending login"))
		return
	}
	key := "2fa|" + strconv.FormatInt(uid, 10)
	if s.limiter.blocked(key) {
		writeErr(w, errStatus(429, "too many attempts"))
		return
	}
	var secret, name string
	s.db.QueryRow(`SELECT totp_secret,username FROM users WHERE id=?`, uid).Scan(&secret, &name)
	if !totpValid(secret, req.Code) {
		s.limiter.failed(key)
		writeErr(w, errStatus(401, "invalid code"))
		return
	}
	s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, sha256Hex(c.Value))
	s.createSession(w, r, uid, false)
	s.audit(r, &Principal{UserID: uid, Username: name}, "login", name, "2fa")
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, sha256Hex(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true})
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var u struct {
		ID                       int64
		Username, Display, Email string
		Totp, Src                string
		AlertEmail               int
		AlertSev                 string
	}
	s.db.QueryRow(`SELECT id,username,display_name,email,totp_secret,auth_source,alert_email,alert_min_severity FROM users WHERE id=?`, p.UserID).Scan(&u.ID, &u.Username, &u.Display, &u.Email, &u.Totp, &u.Src, &u.AlertEmail, &u.AlertSev)
	csrf := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.db.QueryRow(`SELECT csrf FROM sessions WHERE token_hash=?`, sha256Hex(c.Value)).Scan(&csrf)
	}
	var g map[string]any
	s.getSetting("general", &g)
	writeJSON(w, map[string]any{
		"id": u.ID, "username": u.Username, "display_name": u.Display, "email": u.Email,
		"superadmin": p.Super, "totp_enabled": u.Totp != "", "auth_source": u.Src,
		"permissions": p.PermList(), "csrf": csrf, "must_setup_2fa": s.mustSetup2FA(p.UserID),
		"alert_email": u.AlertEmail == 1, "alert_min_severity": u.AlertSev,
		"site_name": g["site_name"], "version": Version, "build": BuildID,
	})
	return nil
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct{ Current, New string }
	if err := readJSON(r, &req); err != nil {
		return err
	}
	var hash, src string
	s.db.QueryRow(`SELECT password_hash, auth_source FROM users WHERE id=?`, p.UserID).Scan(&hash, &src)
	if src != "" && src != "local" {
		return errStatus(400, "your account signs in with single sign-on, so it has no password here")
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Current)) != nil {
		return errStatus(400, "current password is wrong")
	}
	if err := validatePassword(req.New); err != nil {
		return err
	}
	h, _ := bcrypt.GenerateFromPassword([]byte(req.New), 12)
	s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(h), p.UserID)
	// log out other sessions
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, p.UserID, sha256Hex(c.Value))
	}
	s.audit(r, p, "user.password", p.Username, nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func validatePassword(pw string) error {
	if len(pw) < 10 {
		return errStatus(400, "password must be at least 10 characters")
	}
	return nil
}

// ---------- TOTP (RFC 6238) ----------

func totpCode(secret string, t int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return ""
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t/30))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0xf
	code := (binary.BigEndian.Uint32(sum[off:]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%06d", code)
}

func totpValid(secret, code string) bool {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if secret == "" || len(code) != 6 {
		return false
	}
	t := time.Now().Unix()
	for _, d := range []int64{-30, 0, 30} {
		if hmac.Equal([]byte(totpCode(secret, t+d)), []byte(code)) {
			return true
		}
	}
	return false
}

func (s *Server) handle2FASetup(w http.ResponseWriter, r *http.Request, p *Principal) error {
	b := make([]byte, 20)
	copy(b, []byte(randHex(10)))
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte(randHex(10)))
	var site struct {
		Name string `json:"site_name"`
	}
	s.getSetting("general", &site)
	if site.Name == "" {
		site.Name = "PoskillRMM"
	}
	uri := fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s&digits=6&period=30",
		url.PathEscape(site.Name), url.PathEscape(p.Username), secret, url.QueryEscape(site.Name))
	writeJSON(w, map[string]string{"secret": secret, "uri": uri})
	return nil
}

func (s *Server) handle2FAEnable(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct{ Secret, Code string }
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if !totpValid(req.Secret, req.Code) {
		return errStatus(400, "code does not match — check your authenticator's clock")
	}
	s.db.Exec(`UPDATE users SET totp_secret=? WHERE id=?`, req.Secret, p.UserID)
	s.audit(r, p, "user.2fa.enable", p.Username, nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handle2FADisable(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct{ Code string }
	readJSON(r, &req)
	var secret string
	s.db.QueryRow(`SELECT totp_secret FROM users WHERE id=?`, p.UserID).Scan(&secret)
	if !totpValid(secret, req.Code) {
		return errStatus(400, "invalid code")
	}
	s.db.Exec(`UPDATE users SET totp_secret='' WHERE id=?`, p.UserID)
	s.audit(r, p, "user.2fa.disable", p.Username, nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- API tokens ----------

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,name,created_at,last_used,expires_at FROM api_tokens WHERE user_id=? ORDER BY id`, p.UserID)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, c, l, e int64
		var n string
		rows.Scan(&id, &n, &c, &l, &e)
		out = append(out, map[string]any{"id": id, "name": n, "created_at": c, "last_used": l, "expires_at": e})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Name string
		Days int
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Name == "" {
		req.Name = "token"
	}
	// Tokens of SSO accounts always expire (max 90 days), so a token can't outlive the SSO account for long.
	var src string
	s.db.QueryRow(`SELECT auth_source FROM users WHERE id=?`, p.UserID).Scan(&src)
	if src != "" && src != "local" && (req.Days <= 0 || req.Days > 90) {
		if req.Days > 90 {
			return errStatus(400, "tokens for single sign-on accounts can last at most 90 days")
		}
		req.Days = 30
	}
	tok := "prmm_" + randToken(32)
	var exp int64
	if req.Days > 0 {
		exp = now() + int64(req.Days)*86400
	}
	s.db.Exec(`INSERT INTO api_tokens(user_id,name,token_hash,created_at,expires_at) VALUES(?,?,?,?,?)`, p.UserID, req.Name, sha256Hex(tok), now(), exp)
	s.audit(r, p, "token.create", req.Name, nil)
	writeJSON(w, map[string]string{"token": tok})
	return nil
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`DELETE FROM api_tokens WHERE id=? AND user_id=?`, r.PathValue("id"), p.UserID)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleMySessions(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT created_at,expires_at,ip,user_agent FROM sessions WHERE user_id=? AND pending_2fa=0 AND expires_at>? ORDER BY created_at DESC`, p.UserID, now())
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var c, e int64
		var ip, ua string
		rows.Scan(&c, &e, &ip, &ua)
		out = append(out, map[string]any{"created_at": c, "expires_at": e, "ip": ip, "user_agent": ua})
	}
	writeJSON(w, out)
	return nil
}

var _ = sql.ErrNoRows
