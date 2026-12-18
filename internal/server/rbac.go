package server

import (
	"database/sql"
	"encoding/json"
	"sync"
	"time"
)

// PermDef documents a permission for the UI.
type PermDef struct {
	Key    string `json:"key"`
	Area   string `json:"area"`
	Desc   string `json:"desc"`
	Global bool   `json:"global"` // only meaningful with an "all devices" scope
}

// Permissions is the full catalogue. Device-scoped permissions can be granted
// for all devices or only for selected device groups.
var Permissions = []PermDef{
	{"devices.view", "Devices", "View devices, inventory and status", false},
	{"devices.edit", "Devices", "Rename devices, edit notes/tags, set parent, assign groups", false},
	{"devices.delete", "Devices", "Remove devices", false},
	{"devices.power", "Devices", "Reboot / shut down the operating system", false},
	{"metrics.view", "Monitoring", "View monitoring stats and graphs", false},
	{"speedtest.run", "Monitoring", "Run internet speed tests", false},
	{"terminal.use", "Console", "Open a remote root / SYSTEM shell", false},
	{"tunnel.use", "Console", "Open TCP tunnels (SSH, RDP, VNC, SMB, HTTP...) and in-browser VNC", false},
	{"files.read", "Files", "Browse and download files", false},
	{"files.write", "Files", "Upload, edit, rename and delete files", false},
	{"software.view", "Software", "View installed software and available updates", false},
	{"software.manage", "Software", "Install, remove and update software", false},
	{"backstage.processes.view", "Backstage", "View running processes", false},
	{"backstage.processes.kill", "Backstage", "Kill processes", false},
	{"backstage.services.view", "Backstage", "View services / daemons", false},
	{"backstage.services.manage", "Backstage", "Start, stop, restart, enable and disable services", false},
	{"backstage.logs.view", "Backstage", "Read system / event logs", false},
	{"backstage.network.view", "Backstage", "View network connections", false},
	{"backstage.sessions.view", "Backstage", "View logged-in user sessions", false},
	{"scripts.run", "Automation", "Run saved scripts on devices", false},
	{"scripts.run_adhoc", "Automation", "Run ad-hoc (unsaved) scripts on devices", false},
	{"jobs.view", "Automation", "View job history and output", false},
	{"alerts.view", "Alerts", "View alerts", false},
	{"alerts.ack", "Alerts", "Acknowledge and resolve alerts", false},
	{"ipmi.view", "IPMI", "View BMC power state, sensors, event log and FRU", false},
	{"ipmi.power", "IPMI", "Power on / off / cycle / reset and set boot device via BMC", false},
	{"ipmi.console", "IPMI", "Serial-over-LAN console and raw IPMI commands", false},
	{"ipmi.manage", "IPMI", "Add BMCs and edit BMC credentials", false},
	{"virt.view", "Virtualization", "View VMs and containers on hosts", false},
	{"virt.manage", "Virtualization", "Start / stop / restart VMs and containers", false},
	{"agent.manage", "Agents", "Update, restart and uninstall agents", false},
	{"scripts.view", "Automation", "View the script library", true},
	{"scripts.edit", "Automation", "Create, edit and delete library scripts", true},
	{"automation.view", "Automation", "View schedules", true},
	{"automation.manage", "Automation", "Create, edit and delete schedules", true},
	{"alerts.manage", "Alerts", "Create, edit and delete alert rules", true},
	{"agent.deploy", "Agents", "Create enrollment tokens and build / download agents", true},
	{"groups.manage", "Devices", "Create, edit and delete device groups and their agent policies", true},
	{"users.view", "Administration", "View users, user groups and roles", true},
	{"users.manage", "Administration", "Create, edit, disable and delete users and user groups", true},
	{"roles.manage", "Administration", "Create and edit roles and role assignments", true},
	{"sso.manage", "Administration", "Configure single sign-on providers", true},
	{"settings.manage", "Administration", "Change server settings, retention and notifications", true},
	{"audit.view", "Administration", "View the audit log", true},
}

var permIndex = func() map[string]PermDef {
	m := map[string]PermDef{}
	for _, p := range Permissions {
		m[p.Key] = p
	}
	return m
}()

func allPermKeys() []string {
	out := make([]string, len(Permissions))
	for i, p := range Permissions {
		out[i] = p.Key
	}
	return out
}

var builtinRoles = []struct {
	Name, Desc string
	Perms      []string
}{
	{"Administrator", "Full access to everything", allPermKeys()},
	{"Technician", "Full device management, no administration", []string{
		"devices.view", "devices.edit", "devices.power", "metrics.view", "speedtest.run", "terminal.use", "tunnel.use",
		"files.read", "files.write", "software.view", "software.manage",
		"backstage.processes.view", "backstage.processes.kill", "backstage.services.view", "backstage.services.manage",
		"backstage.logs.view", "backstage.network.view", "backstage.sessions.view",
		"scripts.run", "scripts.run_adhoc", "jobs.view", "scripts.view", "scripts.edit", "automation.view",
		"alerts.view", "alerts.ack", "ipmi.view", "ipmi.power", "ipmi.console", "virt.view", "virt.manage", "agent.manage",
	}},
	{"Helpdesk", "Look, diagnose and run approved scripts", []string{
		"devices.view", "metrics.view", "speedtest.run", "files.read", "software.view",
		"backstage.processes.view", "backstage.services.view", "backstage.logs.view", "backstage.network.view", "backstage.sessions.view",
		"scripts.run", "jobs.view", "scripts.view", "alerts.view", "alerts.ack", "ipmi.view", "virt.view",
	}},
	{"Read-only", "View everything, change nothing", []string{
		"devices.view", "metrics.view", "software.view", "backstage.processes.view", "backstage.services.view",
		"backstage.logs.view", "backstage.network.view", "backstage.sessions.view", "jobs.view", "scripts.view",
		"automation.view", "alerts.view", "ipmi.view", "virt.view", "users.view",
	}},
}

// Principal is an authenticated user's effective permissions.
type Principal struct {
	UserID   int64
	Username string
	Super    bool
	global   map[string]bool    // granted for all devices
	scoped   map[string][]int64 // granted for these device groups
	loaded   time.Time
}

func (p *Principal) Can(perm string) bool {
	return p.Super || p.global[perm]
}

// CanAny: has the permission for at least some devices.
func (p *Principal) CanAny(perm string) bool {
	return p.Super || p.global[perm] || len(p.scoped[perm]) > 0
}

// CanGroups checks a device-scoped permission against the device's effective groups.
func (p *Principal) CanGroups(perm string, groups map[int64]bool) bool {
	if p.Can(perm) {
		return true
	}
	for _, g := range p.scoped[perm] {
		if groups[g] {
			return true
		}
	}
	return false
}

func (p *Principal) PermList() map[string]any {
	out := map[string]any{}
	if p.Super {
		for _, k := range allPermKeys() {
			out[k] = true
		}
		return out
	}
	for k := range p.global {
		out[k] = true
	}
	for k, v := range p.scoped {
		if !p.global[k] {
			out[k] = v
		}
	}
	return out
}

type principalCache struct {
	mu sync.Mutex
	m  map[int64]*Principal
}

func (s *Server) invalidatePrincipals() {
	s.pcache.mu.Lock()
	s.pcache.m = map[int64]*Principal{}
	s.pcache.mu.Unlock()
	s.groupCache.Store((*groupInfo)(nil))
}

func (s *Server) loadPrincipal(userID int64) (*Principal, error) {
	s.pcache.mu.Lock()
	if p, ok := s.pcache.m[userID]; ok && time.Since(p.loaded) < 30*time.Second {
		s.pcache.mu.Unlock()
		return p, nil
	}
	s.pcache.mu.Unlock()
	p := &Principal{UserID: userID, global: map[string]bool{}, scoped: map[string][]int64{}, loaded: time.Now()}
	var super, disabled int
	if err := s.db.QueryRow(`SELECT username,is_superadmin,disabled FROM users WHERE id=?`, userID).Scan(&p.Username, &super, &disabled); err != nil {
		return nil, err
	}
	if disabled == 1 {
		return nil, sql.ErrNoRows
	}
	p.Super = super == 1
	rows, err := s.db.Query(`SELECT r.permissions, b.scope_all, b.device_group_ids FROM role_bindings b JOIN roles r ON r.id=b.role_id
		WHERE b.user_id=? OR b.user_group_id IN (SELECT group_id FROM user_group_members WHERE user_id=?)`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var permsJ, groupsJ string
		var all int
		rows.Scan(&permsJ, &all, &groupsJ)
		var perms []string
		var groups []int64
		json.Unmarshal([]byte(permsJ), &perms)
		json.Unmarshal([]byte(groupsJ), &groups)
		for _, pk := range perms {
			if all == 1 {
				p.global[pk] = true
			} else if !permIndex[pk].Global {
				p.scoped[pk] = append(p.scoped[pk], groups...)
			}
		}
	}
	s.pcache.mu.Lock()
	s.pcache.m[userID] = p
	s.pcache.mu.Unlock()
	return p, nil
}

// ---- device group membership (with nesting) ----

type groupInfo struct {
	parents map[int64]int64    // group -> parent
	members map[string][]int64 // device -> direct groups
}

func (s *Server) groups() *groupInfo {
	if g, ok := s.groupCache.Load().(*groupInfo); ok && g != nil {
		return g
	}
	g := &groupInfo{parents: map[int64]int64{}, members: map[string][]int64{}}
	rows, err := s.db.Query(`SELECT id, COALESCE(parent_id,0) FROM device_groups`)
	if err == nil {
		for rows.Next() {
			var id, p int64
			rows.Scan(&id, &p)
			g.parents[id] = p
		}
		rows.Close()
	}
	rows, err = s.db.Query(`SELECT device_id, group_id FROM device_group_members`)
	if err == nil {
		for rows.Next() {
			var d string
			var id int64
			rows.Scan(&d, &id)
			g.members[d] = append(g.members[d], id)
		}
		rows.Close()
	}
	s.groupCache.Store(g)
	return g
}

// deviceGroups returns the device's groups including all ancestor groups.
func (s *Server) deviceGroups(deviceID string) map[int64]bool {
	g := s.groups()
	out := map[int64]bool{}
	for _, id := range g.members[deviceID] {
		for i := 0; id != 0 && !out[id] && i < 50; i++ {
			out[id] = true
			id = g.parents[id]
		}
	}
	return out
}

// descendants of a group including itself.
func (s *Server) groupDescendants(id int64) []int64 {
	g := s.groups()
	out := []int64{id}
	seen := map[int64]bool{id: true}
	for i := 0; i < len(out); i++ {
		for c, p := range g.parents {
			if p == out[i] && !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

func (s *Server) canDevice(p *Principal, perm, deviceID string) bool {
	if p.Can(perm) {
		return true
	}
	if len(p.scoped[perm]) == 0 {
		return false
	}
	return p.CanGroups(perm, s.deviceGroups(deviceID))
}

func (s *Server) seedRBAC() error {
	for _, r := range builtinRoles {
		var id int64
		err := s.db.QueryRow(`SELECT id FROM roles WHERE name=?`, r.Name).Scan(&id)
		if err == sql.ErrNoRows {
			_, err = s.db.Exec(`INSERT INTO roles(name,description,permissions,builtin) VALUES(?,?,?,1)`, r.Name, r.Desc, jsonStr(r.Perms))
		} else if err == nil && r.Name == "Administrator" {
			// keep Administrator in sync with new permissions
			_, err = s.db.Exec(`UPDATE roles SET permissions=? WHERE id=?`, jsonStr(r.Perms), id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ---------- privilege-escalation guards ----------
// Someone with users.manage (but not superadmin) must not be able to give themselves, or anyone, more
// than they already have: not by adding people to powerful user groups, not by mapping an SSO group onto
// one, and not by resetting the password of a more powerful account and signing in as it.

// coversPerm reports whether p holds perm everywhere the grant (all devices, or these device groups) applies.
func (p *Principal) coversPerm(perm string, all bool, groups []int64) bool {
	if p.Can(perm) {
		return true
	}
	if all || permIndex[perm].Global {
		return false
	}
	have := map[int64]bool{}
	for _, g := range p.scoped[perm] {
		have[g] = true
	}
	for _, g := range groups {
		if !have[g] {
			return false
		}
	}
	return true
}

// canGrantUserGroup: membership of this user group grants nothing p doesn't already hold.
func (s *Server) canGrantUserGroup(p *Principal, groupID int64) bool {
	if p.Super {
		return true
	}
	rows, err := s.db.Query(`SELECT r.permissions, b.scope_all, b.device_group_ids FROM role_bindings b JOIN roles r ON r.id=b.role_id WHERE b.user_group_id=?`, groupID)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var permsJ, groupsJ string
		var all int
		rows.Scan(&permsJ, &all, &groupsJ)
		var perms []string
		var groups []int64
		json.Unmarshal([]byte(permsJ), &perms)
		json.Unmarshal([]byte(groupsJ), &groups)
		for _, pk := range perms {
			if !p.coversPerm(pk, all == 1, groups) {
				return false
			}
		}
	}
	return true
}

// canManageUser: p may change / reset / delete the target only if the target has nothing p lacks.
func (s *Server) canManageUser(p *Principal, targetID int64) bool {
	if p.Super {
		return true
	}
	t, err := s.loadPrincipal(targetID)
	if err != nil {
		return true // disabled or missing accounts hold no permissions
	}
	if t.Super {
		return false
	}
	for pk := range t.global {
		if !p.Can(pk) {
			return false
		}
	}
	for pk, groups := range t.scoped {
		if !p.coversPerm(pk, false, groups) {
			return false
		}
	}
	return true
}
