package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// ---------- users ----------

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,username,display_name,email,is_superadmin,disabled,auth_source,totp_secret<>'',created_at,last_login FROM users ORDER BY username`)
	if err != nil {
		return err
	}
	defer rows.Close()
	mem := map[int64][]int64{}
	mr, _ := s.db.Query(`SELECT user_id,group_id FROM user_group_members`)
	if mr != nil {
		for mr.Next() {
			var u, g int64
			mr.Scan(&u, &g)
			mem[u] = append(mem[u], g)
		}
		mr.Close()
	}
	out := []map[string]any{}
	for rows.Next() {
		var id, created, last int64
		var un, dn, em, src string
		var sa, dis int
		var totp bool
		rows.Scan(&id, &un, &dn, &em, &sa, &dis, &src, &totp, &created, &last)
		g := mem[id]
		if g == nil {
			g = []int64{}
		}
		out = append(out, map[string]any{"id": id, "username": un, "display_name": dn, "email": em, "superadmin": sa == 1, "disabled": dis == 1,
			"auth_source": src, "totp_enabled": totp, "created_at": created, "last_login": last, "groups": g})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleSaveUser(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Username    string  `json:"username"`
		DisplayName string  `json:"display_name"`
		Email       string  `json:"email"`
		Password    string  `json:"password"`
		Superadmin  bool    `json:"superadmin"`
		Disabled    bool    `json:"disabled"`
		Groups      []int64 `json:"groups"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Superadmin && !p.Super {
		return errStatus(403, "only superadmins can grant superadmin")
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	idStr := r.PathValue("id")
	var id int64
	if idStr == "" {
		if strings.TrimSpace(req.Username) == "" {
			return errStatus(400, "username required")
		}
		hash := ""
		if req.Password != "" {
			if err := validatePassword(req.Password); err != nil {
				return err
			}
			h, _ := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
			hash = string(h)
		}
		res, err := s.db.Exec(`INSERT INTO users(username,display_name,email,password_hash,is_superadmin,disabled,created_at) VALUES(?,?,?,?,?,?,?)`,
			strings.TrimSpace(req.Username), req.DisplayName, req.Email, hash, b2i(req.Superadmin), b2i(req.Disabled), now())
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return errStatus(409, "username already exists")
			}
			return err
		}
		id, _ = res.LastInsertId()
		s.audit(r, p, "user.create", req.Username, nil)
	} else {
		id, _ = strconv.ParseInt(idStr, 10, 64)
		var wasSuper int
		var src string
		s.db.QueryRow(`SELECT is_superadmin, auth_source FROM users WHERE id=?`, id).Scan(&wasSuper, &src)
		if wasSuper == 1 && !p.Super {
			return errStatus(403, "only superadmins can edit superadmins")
		}
		if id != p.UserID && !s.canManageUser(p, id) {
			return errStatus(403, "this user has permissions you don't have; ask a superadmin")
		}
		if req.Password != "" && src != "" && src != "local" {
			return errStatus(400, "this account signs in with single sign-on, so it can't have a password here")
		}
		if id == p.UserID && (req.Disabled || (!req.Superadmin && p.Super)) {
			return errStatus(400, "you cannot disable yourself or remove your own superadmin flag")
		}
		s.db.Exec(`UPDATE users SET display_name=?, email=?, is_superadmin=?, disabled=? WHERE id=?`, req.DisplayName, req.Email, b2i(req.Superadmin), b2i(req.Disabled), id)
		if req.Password != "" {
			if err := validatePassword(req.Password); err != nil {
				return err
			}
			h, _ := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
			s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(h), id)
			s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
		}
		if req.Disabled {
			s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
			s.db.Exec(`DELETE FROM api_tokens WHERE user_id=?`, id)
		}
		s.audit(r, p, "user.update", req.Username, map[string]any{"superadmin": req.Superadmin, "disabled": req.Disabled, "groups": req.Groups, "password_changed": req.Password != ""})
	}
	if req.Groups != nil {
		// Only groups that grant nothing beyond your own permissions can be added (no self-promotion).
		current := map[int64]bool{}
		if rows, err := s.db.Query(`SELECT group_id FROM user_group_members WHERE user_id=?`, id); err == nil {
			for rows.Next() {
				var g int64
				rows.Scan(&g)
				current[g] = true
			}
			rows.Close()
		}
		for _, g := range req.Groups {
			if !current[g] && !s.canGrantUserGroup(p, g) {
				return errStatus(403, "you can't add users to a group that has permissions you don't have")
			}
		}
		s.db.Exec(`DELETE FROM user_group_members WHERE user_id=?`, id)
		for _, g := range req.Groups {
			s.db.Exec(`INSERT OR IGNORE INTO user_group_members(user_id,group_id) VALUES(?,?)`, id, g)
		}
	}
	s.invalidatePrincipals()
	writeJSON(w, map[string]int64{"id": id})
	return nil
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == p.UserID {
		return errStatus(400, "you cannot delete yourself")
	}
	var super int
	var name string
	s.db.QueryRow(`SELECT is_superadmin,username FROM users WHERE id=?`, id).Scan(&super, &name)
	if (super == 1 && !p.Super) || !s.canManageUser(p, id) {
		return errForbidden
	}
	s.db.Exec(`DELETE FROM users WHERE id=?`, id)
	s.invalidatePrincipals()
	s.audit(r, p, "user.delete", name, nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleReset2FA(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !s.canManageUser(p, id) {
		return errStatus(403, "this user has permissions you don't have; ask a superadmin")
	}
	s.db.Exec(`UPDATE users SET totp_secret='' WHERE id=?`, id)
	s.audit(r, p, "user.2fa.reset", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- user groups ----------

func (s *Server) handleListUserGroups(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT g.id,g.name,g.description,g.sso_mapping,(SELECT COUNT(*) FROM user_group_members m WHERE m.group_id=g.id) FROM user_groups g ORDER BY g.name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var n int
		var name, d, m string
		rows.Scan(&id, &name, &d, &m, &n)
		out = append(out, map[string]any{"id": id, "name": name, "description": d, "sso_mapping": m, "members": n})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleSaveUserGroup(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		SSOMapping  string `json:"sso_mapping"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Name == "" {
		return errStatus(400, "name required")
	}
	if id := r.PathValue("id"); id != "" {
		gid, _ := strconv.ParseInt(id, 10, 64)
		var oldMap string
		s.db.QueryRow(`SELECT sso_mapping FROM user_groups WHERE id=?`, gid).Scan(&oldMap)
		// Mapping an SSO group onto a user group hands out its permissions at the next login.
		if oldMap != req.SSOMapping && !s.canGrantUserGroup(p, gid) {
			return errStatus(403, "you can't change the SSO mapping of a group that has permissions you don't have")
		}
		s.db.Exec(`UPDATE user_groups SET name=?,description=?,sso_mapping=? WHERE id=?`, req.Name, req.Description, req.SSOMapping, id)
	} else {
		if _, err := s.db.Exec(`INSERT INTO user_groups(name,description,sso_mapping) VALUES(?,?,?)`, req.Name, req.Description, req.SSOMapping); err != nil {
			return errStatus(409, "group exists")
		}
	}
	s.invalidatePrincipals()
	s.audit(r, p, "usergroup.save", req.Name, req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteUserGroup(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`DELETE FROM user_groups WHERE id=?`, r.PathValue("id"))
	s.invalidatePrincipals()
	s.audit(r, p, "usergroup.delete", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- roles & bindings ----------

func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,name,description,permissions,builtin FROM roles ORDER BY builtin DESC, name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var b int
		var n, d, perms string
		rows.Scan(&id, &n, &d, &perms, &b)
		out = append(out, map[string]any{"id": id, "name": n, "description": d, "permissions": json.RawMessage(perms), "builtin": b == 1})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleSaveRole(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	var perms []string
	for _, k := range req.Permissions {
		if _, ok := permIndex[k]; ok {
			// you cannot grant what you do not have
			if !p.Super && !p.Can(k) {
				return errStatus(403, "you cannot grant permission %s", k)
			}
			perms = append(perms, k)
		}
	}
	if perms == nil {
		perms = []string{}
	}
	if id := r.PathValue("id"); id != "" {
		var builtin int
		var name string
		s.db.QueryRow(`SELECT builtin,name FROM roles WHERE id=?`, id).Scan(&builtin, &name)
		if builtin == 1 && name == "Administrator" {
			return errStatus(400, "the Administrator role cannot be edited")
		}
		s.db.Exec(`UPDATE roles SET name=?,description=?,permissions=? WHERE id=?`, req.Name, req.Description, jsonStr(perms), id)
	} else {
		if _, err := s.db.Exec(`INSERT INTO roles(name,description,permissions) VALUES(?,?,?)`, req.Name, req.Description, jsonStr(perms)); err != nil {
			return errStatus(409, "role exists")
		}
	}
	s.invalidatePrincipals()
	s.audit(r, p, "role.save", req.Name, perms)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var builtin int
	s.db.QueryRow(`SELECT builtin FROM roles WHERE id=?`, r.PathValue("id")).Scan(&builtin)
	if builtin == 1 {
		return errStatus(400, "built-in roles cannot be deleted")
	}
	s.db.Exec(`DELETE FROM roles WHERE id=?`, r.PathValue("id"))
	s.invalidatePrincipals()
	s.audit(r, p, "role.delete", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleListBindings(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT b.id,b.role_id,r.name,COALESCE(b.user_id,0),COALESCE(u.username,''),COALESCE(b.user_group_id,0),COALESCE(g.name,''),b.scope_all,b.device_group_ids
		FROM role_bindings b JOIN roles r ON r.id=b.role_id LEFT JOIN users u ON u.id=b.user_id LEFT JOIN user_groups g ON g.id=b.user_group_id ORDER BY b.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, rid, uid, gid int64
		var rn, un, gn, dg string
		var all int
		rows.Scan(&id, &rid, &rn, &uid, &un, &gid, &gn, &all, &dg)
		out = append(out, map[string]any{"id": id, "role_id": rid, "role": rn, "user_id": uid, "username": un, "user_group_id": gid, "user_group": gn, "scope_all": all == 1, "device_groups": json.RawMessage(dg)})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleCreateBinding(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		RoleID       int64   `json:"role_id"`
		UserID       int64   `json:"user_id"`
		UserGroupID  int64   `json:"user_group_id"`
		ScopeAll     bool    `json:"scope_all"`
		DeviceGroups []int64 `json:"device_groups"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if (req.UserID == 0) == (req.UserGroupID == 0) {
		return errStatus(400, "choose either a user or a user group")
	}
	if !req.ScopeAll && len(req.DeviceGroups) == 0 {
		return errStatus(400, "choose 'all devices' or at least one device group")
	}
	var perms string
	if err := s.db.QueryRow(`SELECT permissions FROM roles WHERE id=?`, req.RoleID).Scan(&perms); err != nil {
		return errStatus(404, "role not found")
	}
	if !p.Super {
		var ps []string
		json.Unmarshal([]byte(perms), &ps)
		for _, k := range ps {
			if !p.Can(k) {
				return errStatus(403, "you cannot assign a role containing %s", k)
			}
		}
	}
	var uid, gid any
	if req.UserID > 0 {
		uid = req.UserID
	}
	if req.UserGroupID > 0 {
		gid = req.UserGroupID
	}
	all := 0
	if req.ScopeAll {
		all = 1
		req.DeviceGroups = []int64{}
	}
	if _, err := s.db.Exec(`INSERT INTO role_bindings(role_id,user_id,user_group_id,scope_all,device_group_ids) VALUES(?,?,?,?,?)`, req.RoleID, uid, gid, all, jsonStr(req.DeviceGroups)); err != nil {
		return err
	}
	s.invalidatePrincipals()
	s.audit(r, p, "binding.create", "", req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteBinding(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`DELETE FROM role_bindings WHERE id=?`, r.PathValue("id"))
	s.invalidatePrincipals()
	s.audit(r, p, "binding.delete", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- settings ----------

const masked = "********"

var settingPerms = map[string]string{
	"general":       "settings.manage",
	"retention":     "settings.manage",
	"notifications": "settings.manage",
	"sso":           "sso.manage",
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request, p *Principal) error {
	key := r.PathValue("key")
	perm, ok := settingPerms[key]
	if !ok {
		return errNotFound
	}
	if !p.Can(perm) {
		return errForbidden
	}
	switch key {
	case "sso":
		ps := s.ssoProviders()
		for i := range ps {
			if ps[i].ClientSecret != "" {
				ps[i].ClientSecret = masked
			}
		}
		if ps == nil {
			ps = []SSOProvider{}
		}
		writeJSON(w, map[string]any{"providers": ps, "redirect_base": s.requestOrigin(r) + "/api/auth/sso/", "all_urls": s.allURLs()})
	case "notifications":
		var n notifySettings
		s.getSetting("notifications", &n)
		if n.Email.Password != "" {
			n.Email.Password = masked
		}
		writeJSON(w, n)
	default:
		var v any
		s.getSetting(key, &v)
		writeJSON(w, v)
	}
	return nil
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request, p *Principal) error {
	key := r.PathValue("key")
	perm, ok := settingPerms[key]
	if !ok {
		return errNotFound
	}
	if !p.Can(perm) {
		return errForbidden
	}
	switch key {
	case "sso":
		var req struct {
			Providers []SSOProvider `json:"providers"`
		}
		if err := readJSON(r, &req); err != nil {
			return err
		}
		old := map[string]string{}
		for _, o := range s.ssoProviders() {
			old[o.ID] = o.ClientSecret
		}
		for i := range req.Providers {
			pr := &req.Providers[i]
			if pr.ID == "" {
				pr.ID = strings.ToLower(randHex(4))
			}
			pr.Issuer = strings.TrimSpace(pr.Issuer)
			if pr.ClientSecret == masked || pr.ClientSecret == "" {
				pr.ClientSecret = old[pr.ID]
			} else {
				pr.ClientSecret = s.encrypt(pr.ClientSecret)
			}
		}
		s.setSetting("sso", req.Providers)
		s.oidc.invalidate()
		s.audit(r, p, "settings.sso", "", len(req.Providers))
	case "notifications":
		var n notifySettings
		if err := readJSON(r, &n); err != nil {
			return err
		}
		var old notifySettings
		s.getSetting("notifications", &old)
		if n.Email.Password == masked || n.Email.Password == "" {
			n.Email.Password = old.Email.Password
		} else {
			n.Email.Password = s.encrypt(n.Email.Password)
		}
		s.setSetting("notifications", n)
		s.audit(r, p, "settings.notifications", "", nil)
	default:
		var v map[string]any
		if err := readJSON(r, &v); err != nil {
			return err
		}
		s.setSetting(key, v)
		s.audit(r, p, "settings."+key, "", v)
	}
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request, p *Principal) error {
	if err := s.notify("PoskillRMM test notification from "+p.Username, "", "critical", false); err != nil {
		return errStatus(422, "%v", err)
	}
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// handleTestEmail sends a sample alert email using the saved SMTP settings.
func (s *Server) handleTestEmail(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		To string `json:"to"`
	}
	readJSON(r, &req)
	to := splitAddrs(req.To)
	if len(to) == 0 {
		var email string
		s.db.QueryRow(`SELECT email FROM users WHERE id=?`, p.UserID).Scan(&email)
		to = splitAddrs(email)
	}
	if len(to) == 0 {
		return errStatus(400, "enter an address to send the test to")
	}
	if p.UserID != 0 && !p.Can("settings.manage") {
		// regular users may only test their own address
		var email string
		s.db.QueryRow(`SELECT email FROM users WHERE id=?`, p.UserID).Scan(&email)
		to = splitAddrs(email)
	}
	es := s.emailSettings()
	if es.Host == "" {
		return errStatus(400, "email is not configured yet (Administration → Notifications)")
	}
	m := s.buildAlertMail(alertMail{Rule: alertRule{Name: "Test alert", Metric: "cpu", Op: ">", Threshold: 90, Severity: "warning"}, DeviceID: "", Message: "This is a test email from PoskillRMM — email alerts are working.", Value: 97.5})
	m.Subject = "[TEST] PoskillRMM email alerts"
	m.To = to
	if err := s.smtpSend(es, []mailMsg{m}); err != nil {
		return errStatus(422, "%v", err)
	}
	s.audit(r, p, "email.test", strings.Join(to, ","), nil)
	writeJSON(w, map[string]any{"ok": true, "to": to})
	return nil
}

// handleMyAlertEmail: per-user email alert subscription (and email address for local users).
func (s *Server) handleMyAlertEmail(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Enabled     bool   `json:"enabled"`
		MinSeverity string `json:"min_severity"`
		Email       string `json:"email"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if sevRank[req.MinSeverity] == 0 && req.MinSeverity != "info" {
		req.MinSeverity = "warning"
	}
	if e := strings.TrimSpace(req.Email); e != "" {
		if len(splitAddrs(e)) != 1 {
			return errStatus(400, "invalid email address")
		}
		var src string
		s.db.QueryRow(`SELECT auth_source FROM users WHERE id=?`, p.UserID).Scan(&src)
		if src == "local" {
			s.db.Exec(`UPDATE users SET email=? WHERE id=?`, e, p.UserID)
		}
	}
	en := 0
	if req.Enabled {
		en = 1
	}
	s.db.Exec(`UPDATE users SET alert_email=?, alert_min_severity=? WHERE id=?`, en, req.MinSeverity, p.UserID)
	s.audit(r, p, "user.alert_email", p.Username, req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, p *Principal) error {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 300
	}
	where, args := []string{"1=1"}, []any{}
	if u := q.Get("user"); u != "" {
		where, args = append(where, "username LIKE ?"), append(args, "%"+u+"%")
	}
	if a := q.Get("action"); a != "" {
		where, args = append(where, "action LIKE ?"), append(args, "%"+a+"%")
	}
	if t := q.Get("target"); t != "" {
		where, args = append(where, "target LIKE ?"), append(args, "%"+t+"%")
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT id,ts,username,action,target,details,ip FROM audit WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, ts int64
		var u, a, t, d, ip string
		rows.Scan(&id, &ts, &u, &a, &t, &d, &ip)
		out = append(out, map[string]any{"id": id, "ts": ts, "username": u, "action": a, "target": t, "details": d, "ip": ip})
	}
	writeJSON(w, out)
	return nil
}

var _ = sql.ErrNoRows
