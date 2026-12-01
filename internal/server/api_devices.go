package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nulljayden/poskillrmm/internal/proto"
)

func ctxTimeout(sec int) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Duration(sec)*time.Second)
}

type deviceRow struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Hostname        string          `json:"hostname"`
	Kind            string          `json:"kind"`
	OS              string          `json:"os"`
	Platform        string          `json:"platform"`
	PlatformVersion string          `json:"platform_version"`
	Arch            string          `json:"arch"`
	AgentVersion    string          `json:"agent_version"`
	Features        json.RawMessage `json:"features"`
	LocalDisabled   json.RawMessage `json:"local_disabled"`
	ParentID        string          `json:"parent_id"`
	ParentAuto      bool            `json:"parent_auto"`
	EnrolledAt      int64           `json:"enrolled_at"`
	LastSeen        int64           `json:"last_seen"`
	Online          bool            `json:"online"`
	Transport       string          `json:"transport"`
	Latest          json.RawMessage `json:"latest"`
	Notes           string          `json:"notes"`
	Tags            json.RawMessage `json:"tags"`
	Groups          []int64         `json:"groups"`
	IPMIAddress     string          `json:"ipmi_address,omitempty"`
	IPMIPort        int             `json:"ipmi_port,omitempty"`
	IPMIUser        string          `json:"ipmi_user,omitempty"`
	IPMIProtocol    string          `json:"ipmi_protocol,omitempty"`
	IPMIProxyID     string          `json:"ipmi_proxy_id,omitempty"`
	IPMIState       string          `json:"ipmi_state,omitempty"`
	HasIPMIPass     bool            `json:"has_ipmi_password,omitempty"`
	OpenAlerts      int             `json:"open_alerts"`
	Inventory       json.RawMessage `json:"inventory,omitempty"`
	IPs             []string        `json:"ips,omitempty"`
}

const deviceCols = `id,name,hostname,kind,os,platform,platform_version,arch,agent_version,features,local_disabled,COALESCE(parent_id,''),parent_auto,enrolled_at,last_seen,transport,latest,notes,tags,ipmi_address,ipmi_port,ipmi_user,ipmi_protocol,ipmi_proxy_id,ipmi_state,ipmi_pass_enc<>'',inventory`

func (s *Server) scanDevice(sc interface{ Scan(...any) error }, withInv bool) (*deviceRow, error) {
	d := &deviceRow{}
	var feats, ld, latest, tags, inv string
	var pa int
	err := sc.Scan(&d.ID, &d.Name, &d.Hostname, &d.Kind, &d.OS, &d.Platform, &d.PlatformVersion, &d.Arch, &d.AgentVersion,
		&feats, &ld, &d.ParentID, &pa, &d.EnrolledAt, &d.LastSeen, &d.Transport, &latest, &d.Notes, &tags,
		&d.IPMIAddress, &d.IPMIPort, &d.IPMIUser, &d.IPMIProtocol, &d.IPMIProxyID, &d.IPMIState, &d.HasIPMIPass, &inv)
	if err != nil {
		return nil, err
	}
	d.ParentAuto = pa == 1
	d.Features, d.LocalDisabled, d.Latest, d.Tags = json.RawMessage(feats), json.RawMessage(ld), json.RawMessage(latest), json.RawMessage(tags)
	if d.Kind == "bmc" {
		d.Online = d.IPMIState != "" && d.LastSeen > now()-900
	} else {
		d.Online = s.hub.Online(d.ID)
	}
	var iv struct {
		IPs []string `json:"ips"`
	}
	json.Unmarshal([]byte(inv), &iv)
	d.IPs = iv.IPs
	if withInv {
		d.Inventory = json.RawMessage(inv)
	}
	g := s.groups()
	d.Groups = append([]int64{}, g.members[d.ID]...)
	return d, nil
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request, p *Principal) error {
	if !p.CanAny("devices.view") {
		return errForbidden
	}
	rows, err := s.db.Query(`SELECT ` + deviceCols + ` FROM devices ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return err
	}
	defer rows.Close()
	alerts := map[string]int{}
	ar, _ := s.db.Query(`SELECT device_id, COUNT(*) FROM alerts WHERE status<>'resolved' GROUP BY device_id`)
	if ar != nil {
		for ar.Next() {
			var id string
			var n int
			ar.Scan(&id, &n)
			alerts[id] = n
		}
		ar.Close()
	}
	out := []*deviceRow{}
	for rows.Next() {
		d, err := s.scanDevice(rows, false)
		if err != nil {
			return err
		}
		if !s.canDevice(p, "devices.view", d.ID) {
			continue
		}
		d.OpenAlerts = alerts[d.ID]
		out = append(out, d)
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) getDevice(id string, withInv bool) (*deviceRow, error) {
	return s.scanDevice(s.db.QueryRow(`SELECT `+deviceCols+` FROM devices WHERE id=?`, id), withInv)
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "devices.view", id) {
		return errForbidden
	}
	d, err := s.getDevice(id, true)
	if err != nil {
		return err
	}
	s.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE device_id=? AND status<>'resolved'`, id).Scan(&d.OpenAlerts)
	// which permissions does the viewer have on this device
	perms := map[string]bool{}
	for _, pd := range Permissions {
		if !pd.Global && s.canDevice(p, pd.Key, id) {
			perms[pd.Key] = true
		}
	}
	pol := s.mergedPolicy(id)
	var children []string
	rows, _ := s.db.Query(`SELECT id FROM devices WHERE parent_id=?`, id)
	if rows != nil {
		for rows.Next() {
			var c string
			rows.Scan(&c)
			children = append(children, c)
		}
		rows.Close()
	}
	conn := map[string]any{}
	if c := s.hub.Get(id); c != nil {
		conn = map[string]any{"transport": c.Transport, "connected": c.Connected.Unix()}
	}
	writeJSON(w, map[string]any{"device": d, "perms": perms, "policy": pol, "children": children, "connection": conn})
	return nil
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	var req struct {
		Name         *string   `json:"name"`
		Notes        *string   `json:"notes"`
		Tags         *[]string `json:"tags"`
		ParentID     *string   `json:"parent_id"`
		Groups       *[]int64  `json:"groups"`
		IPMIAddress  *string   `json:"ipmi_address"`
		IPMIPort     *int      `json:"ipmi_port"`
		IPMIUser     *string   `json:"ipmi_user"`
		IPMIPassword *string   `json:"ipmi_password"`
		IPMIProtocol *string   `json:"ipmi_protocol"`
		IPMIProxyID  *string   `json:"ipmi_proxy_id"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	ipmiChange := req.IPMIAddress != nil || req.IPMIPort != nil || req.IPMIUser != nil || req.IPMIPassword != nil || req.IPMIProtocol != nil || req.IPMIProxyID != nil
	if ipmiChange && !s.canDevice(p, "ipmi.manage", id) {
		return errForbidden
	}
	if (req.Name != nil || req.Notes != nil || req.Tags != nil || req.ParentID != nil || req.Groups != nil) && !s.canDevice(p, "devices.edit", id) {
		return errForbidden
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		s.db.Exec(`UPDATE devices SET name=? WHERE id=?`, strings.TrimSpace(*req.Name), id)
	}
	if req.Notes != nil {
		s.db.Exec(`UPDATE devices SET notes=? WHERE id=?`, *req.Notes, id)
	}
	if req.Tags != nil {
		s.db.Exec(`UPDATE devices SET tags=? WHERE id=?`, jsonStr(*req.Tags), id)
	}
	if req.ParentID != nil {
		if *req.ParentID == id {
			return errStatus(400, "a device cannot be its own parent")
		}
		var parent any
		if *req.ParentID != "" {
			parent = *req.ParentID
		}
		s.db.Exec(`UPDATE devices SET parent_id=?, parent_auto=0 WHERE id=?`, parent, id)
	}
	if req.Groups != nil {
		// only touch non-automatic groups the user can see
		s.db.Exec(`DELETE FROM device_group_members WHERE device_id=? AND group_id IN (SELECT id FROM device_groups WHERE auto_kind='')`, id)
		for _, g := range *req.Groups {
			s.db.Exec(`INSERT OR IGNORE INTO device_group_members(device_id,group_id) SELECT ?, id FROM device_groups WHERE id=? AND auto_kind=''`, id, g)
		}
		s.invalidatePrincipals()
		s.hub.pushPolicy(id)
	}
	if req.IPMIAddress != nil {
		s.db.Exec(`UPDATE devices SET ipmi_address=? WHERE id=?`, strings.TrimSpace(*req.IPMIAddress), id)
	}
	if req.IPMIPort != nil {
		s.db.Exec(`UPDATE devices SET ipmi_port=? WHERE id=?`, *req.IPMIPort, id)
	}
	if req.IPMIUser != nil {
		s.db.Exec(`UPDATE devices SET ipmi_user=? WHERE id=?`, *req.IPMIUser, id)
	}
	if req.IPMIPassword != nil && *req.IPMIPassword != "" {
		s.db.Exec(`UPDATE devices SET ipmi_pass_enc=? WHERE id=?`, s.encrypt(*req.IPMIPassword), id)
	}
	if req.IPMIProtocol != nil {
		s.db.Exec(`UPDATE devices SET ipmi_protocol=? WHERE id=?`, *req.IPMIProtocol, id)
	}
	if req.IPMIProxyID != nil {
		s.db.Exec(`UPDATE devices SET ipmi_proxy_id=? WHERE id=?`, *req.IPMIProxyID, id)
	}
	req.IPMIPassword = nil
	s.audit(r, p, "device.update", id, req)
	d, err := s.getDevice(id, false)
	if err != nil {
		return err
	}
	s.events.publish(Event{Type: "device.updated", DeviceID: id})
	writeJSON(w, d)
	return nil
}

func (s *Server) deleteDevice(id string) {
	s.db.Exec(`DELETE FROM devices WHERE id=?`, id)
	s.db.Exec(`DELETE FROM metrics WHERE device_id=?`, id)
	s.db.Exec(`DELETE FROM speedtests WHERE device_id=?`, id)
	s.db.Exec(`DELETE FROM alerts WHERE device_id=?`, id)
	s.db.Exec(`DELETE FROM job_results WHERE device_id=?`, id)
	s.db.Exec(`UPDATE devices SET ipmi_proxy_id='' WHERE ipmi_proxy_id=?`, id)
	if c := s.hub.Get(id); c != nil {
		s.hub.unregister(c)
	}
	s.groupCache.Store((*groupInfo)(nil))
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "devices.delete", id) {
		return errForbidden
	}
	if r.URL.Query().Get("uninstall") == "1" && s.hub.Online(id) {
		if !s.canDevice(p, "agent.manage", id) {
			return errForbidden
		}
		ctx, cancel := ctxTimeout(15)
		s.hub.Call(ctx, id, "agent.uninstall", nil)
		cancel()
	}
	s.deleteDevice(id)
	s.audit(r, p, "device.delete", id, nil)
	s.events.publish(Event{Type: "device.deleted", DeviceID: id})
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleCreateBMC(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Name     string  `json:"name"`
		Address  string  `json:"address"`
		Port     int     `json:"port"`
		Username string  `json:"username"`
		Password string  `json:"password"`
		Protocol string  `json:"protocol"`
		ProxyID  string  `json:"proxy_id"`
		HostID   string  `json:"host_id"`
		Groups   []int64 `json:"groups"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.ProxyID == "" {
		return errStatus(400, "choose an agent on the BMC's network to act as proxy")
	}
	if !p.Can("ipmi.manage") && !s.canDevice(p, "ipmi.manage", req.ProxyID) {
		return errForbidden
	}
	if req.Address == "" && req.ProxyID != req.HostID {
		return errStatus(400, "BMC address required (leave empty only for in-band access from the host's own agent)")
	}
	if req.Protocol == "" {
		req.Protocol = "auto"
	}
	if req.Name == "" {
		req.Name = "BMC " + req.Address
	}
	id := randHex(12)
	_, err := s.db.Exec(`INSERT INTO devices(id,name,hostname,kind,enrolled_at,ipmi_address,ipmi_port,ipmi_user,ipmi_pass_enc,ipmi_protocol,ipmi_proxy_id,inventory) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, req.Name, req.Address, "bmc", now(), req.Address, req.Port, req.Username, s.encrypt(req.Password), req.Protocol, req.ProxyID, jsonStr(map[string]any{"ips": []string{req.Address}}))
	if err != nil {
		return err
	}
	s.db.Exec(`INSERT OR IGNORE INTO device_group_members(device_id,group_id) SELECT ?, id FROM device_groups WHERE auto_kind='bmc'`, id)
	for _, g := range req.Groups {
		s.db.Exec(`INSERT OR IGNORE INTO device_group_members(device_id,group_id) VALUES(?,?)`, id, g)
	}
	if req.HostID != "" {
		// BMC -> host OS -> VMs/containers
		s.db.Exec(`UPDATE devices SET parent_id=?, parent_auto=0 WHERE id=?`, id, req.HostID)
	}
	s.groupCache.Store((*groupInfo)(nil))
	s.audit(r, p, "bmc.create", id, map[string]string{"address": req.Address, "proxy": req.ProxyID})
	go s.pollBMC(id)
	writeJSON(w, map[string]string{"id": id})
	return nil
}

// rpcPerms maps agent RPC methods callable from the UI to required permissions.
var rpcPerms = map[string]string{
	"inventory":        "devices.view",
	"agent.info":       "devices.view",
	"metrics.now":      "metrics.view",
	"terminal.shells":  "terminal.use",
	"fs.roots":         "files.read",
	"fs.list":          "files.read",
	"fs.read":          "files.read",
	"fs.mkdir":         "files.write",
	"fs.delete":        "files.write",
	"fs.rename":        "files.write",
	"fs.write":         "files.write",
	"fs.chmod":         "files.write",
	"sw.managers":      "software.view",
	"sw.list":          "software.view",
	"sw.updates":       "software.view",
	"sw.search":        "software.view",
	"sw.action":        "software.manage",
	"apps.catalog":     "software.view",
	"script.languages": "scripts.run",
	"proc.list":        "backstage.processes.view",
	"proc.kill":        "backstage.processes.kill",
	"svc.list":         "backstage.services.view",
	"svc.action":       "backstage.services.manage",
	"logs.read":        "backstage.logs.view",
	"logs.sources":     "backstage.logs.view",
	"net.conns":        "backstage.network.view",
	"sessions":         "backstage.sessions.view",
	"sys.power":        "devices.power",
	"tunnel.check":     "tunnel.use",
	"virt.list":        "virt.view",
	"virt.action":      "virt.manage",
}

var readOnlyRPC = map[string]bool{
	"inventory": true, "agent.info": true, "metrics.now": true, "terminal.shells": true, "fs.roots": true, "fs.list": true,
	"sw.managers": true, "apps.catalog": true, "sw.list": true, "sw.updates": true, "sw.search": true, "script.languages": true, "proc.list": true,
	"svc.list": true, "logs.read": true, "logs.sources": true, "net.conns": true, "sessions": true, "virt.list": true, "tunnel.check": true,
}

func (s *Server) handleDeviceRPC(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, method := r.PathValue("id"), r.PathValue("method")
	perm, ok := rpcPerms[method]
	if !ok {
		return errStatus(400, "unknown method")
	}
	if !s.canDevice(p, perm, id) {
		return errForbidden
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if len(body) == 0 {
		body = []byte("{}")
	}
	timeout := 60
	if method == "sw.action" || method == "sw.updates" {
		timeout = 7200
	}
	if !readOnlyRPC[method] {
		s.audit(r, p, "rpc."+method, id, string(body))
	}
	if wantsAsync(r) {
		tid := s.startTask(p, func() (any, error) {
			ctx, cancel := ctxTimeout(timeout)
			defer cancel()
			return s.hub.Call(ctx, id, method, json.RawMessage(body))
		})
		writeJSON(w, map[string]string{"task": tid})
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeout)*time.Second)
	defer cancel()
	res, err := s.hub.Call(ctx, id, method, json.RawMessage(body))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(res)
	return nil
}

func (s *Server) handleAgentAction(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, action := r.PathValue("id"), r.PathValue("action")
	if !s.canDevice(p, "agent.manage", id) {
		return errForbidden
	}
	s.audit(r, p, "agent."+action, id, nil)
	if wantsAsync(r) {
		writeJSON(w, map[string]string{"task": s.startTask(p, func() (any, error) { return s.agentAction(id, action) })})
		return nil
	}
	res, err := s.agentAction(id, action)
	if err != nil {
		return err
	}
	writeJSON(w, res)
	return nil
}

func (s *Server) agentAction(id, action string) (any, error) {
	ctx, cancel := ctxTimeout(900)
	defer cancel()
	switch action {
	case "restart":
		return s.hub.Call(ctx, id, "agent.restart", nil)
	case "uninstall":
		return s.hub.Call(ctx, id, "agent.uninstall", nil)
	case "update":
		var osName, arch, featJ string
		if err := s.db.QueryRow(`SELECT os,arch,features FROM devices WHERE id=?`, id).Scan(&osName, &arch, &featJ); err != nil {
			return nil, err
		}
		var feats []string
		json.Unmarshal([]byte(featJ), &feats)
		b, err := s.builder.Build(ctx, BuildSpec{OS: osName, Arch: arch, Features: feats})
		if err != nil {
			return nil, err
		}
		return s.hub.Call(ctx, id, "agent.update", map[string]string{"url": "/agent/update/binary", "sha256": b.SHA256})
	case "policy":
		s.hub.pushPolicy(id)
		return map[string]bool{"ok": true}, nil
	}
	return nil, errStatus(400, "unknown action")
}

// ---------- streams to the browser ----------

func (s *Server) upgradeBrowser(w http.ResponseWriter, r *http.Request) (*proto.WSFrameConn, error) {
	up := browserUpgrader
	up.Subprotocols = []string{"binary"}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return nil, err
	}
	return proto.NewWSFrameConn(ws), nil
}

func wsError(fc proto.FrameConn, err error) {
	fc.WriteFrame(websocket.TextMessage, proto.MustJSON(map[string]string{"error": err.Error()}))
	fc.Close()
}

func (s *Server) relayStream(w http.ResponseWriter, r *http.Request, perm, kind string, params any, deviceID, auditAction, auditDetail string) {
	p, err := s.wsAuth(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	target := r.PathValue("id")
	if !s.canDevice(p, perm, target) {
		writeErr(w, errForbidden)
		return
	}
	if deviceID == "" {
		deviceID = target
	}
	bfc, err := s.upgradeBrowser(w, r)
	if err != nil {
		return
	}
	afc, err := s.hub.OpenStream(r.Context(), deviceID, kind, params)
	if err != nil {
		wsError(bfc, err)
		return
	}
	s.audit(r, p, auditAction, target, auditDetail)
	start := time.Now()
	proto.Pipe(bfc, afc)
	s.audit(r, p, auditAction+".close", target, fmt.Sprintf("duration %s", time.Since(start).Round(time.Second)))
}

func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	s.relayStream(w, r, "terminal.use", "terminal", map[string]any{"cols": cols, "rows": rows, "shell": q.Get("shell")}, "", "terminal.open", q.Get("shell"))
}

func (s *Server) handleTunnelWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	port, _ := strconv.Atoi(q.Get("port"))
	host := q.Get("host")
	if host == "" {
		host = "127.0.0.1"
	}
	s.relayStream(w, r, "tunnel.use", "tunnel", map[string]any{"host": host, "port": port}, "", "tunnel.open", fmt.Sprintf("%s:%d", host, port))
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	path := r.URL.Query().Get("path")
	if !s.canDevice(p, "files.read", id) {
		return errForbidden
	}
	fc, err := s.hub.OpenStream(r.Context(), id, "file.read", map[string]string{"path": path})
	if err != nil {
		return err
	}
	defer fc.Close()
	t, d, err := fc.ReadFrame()
	if err != nil {
		return err
	}
	var hdr struct {
		Name  string `json:"name"`
		Size  int64  `json:"size"`
		Error string `json:"error"`
	}
	if t != proto.FrameText || json.Unmarshal(d, &hdr) != nil {
		return errStatus(422, "bad stream header")
	}
	if hdr.Error != "" {
		return errStatus(422, "%s", hdr.Error)
	}
	s.audit(r, p, "file.download", id, path)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(hdr.Name, `"`, "")))
	if hdr.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(hdr.Size, 10))
	}
	for {
		t, d, err := fc.ReadFrame()
		if err != nil {
			return nil
		}
		if t == proto.FrameText {
			return nil // eof or error after headers were sent
		}
		if _, err := w.Write(d); err != nil {
			return nil
		}
	}
}

func (s *Server) handleFileUpload(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	path := r.URL.Query().Get("path")
	if !s.canDevice(p, "files.write", id) {
		return errForbidden
	}
	fc, err := s.hub.OpenStream(r.Context(), id, "file.write", map[string]string{"path": path})
	if err != nil {
		return err
	}
	defer fc.Close()
	t, d, err := fc.ReadFrame()
	if err != nil {
		return err
	}
	if t != proto.FrameText || !strings.Contains(string(d), "ready") {
		return errStatus(422, "%s", string(d))
	}
	buf := make([]byte, 256<<10)
	var total int64
	for {
		n, rerr := io.ReadFull(r.Body, buf)
		if n > 0 {
			total += int64(n)
			if err := fc.WriteFrame(proto.FrameBinary, append([]byte(nil), buf[:n]...)); err != nil {
				return err
			}
		}
		if rerr != nil {
			break
		}
	}
	fc.WriteFrame(proto.FrameText, []byte(`{"eof":true}`))
	t, d, err = fc.ReadFrame()
	if err != nil {
		return err
	}
	var res map[string]any
	json.Unmarshal(d, &res)
	if e, ok := res["error"].(string); ok {
		return errStatus(422, "%s", e)
	}
	s.audit(r, p, "file.upload", id, map[string]any{"path": path, "bytes": total})
	writeJSON(w, res)
	return nil
}

// ---------- IPMI ----------

type bmcTarget struct {
	proxy  string
	params map[string]any
}

// resolveBMC returns the proxy agent and connection parameters for a BMC device,
// or for a host's own BMC (in-band).
func (s *Server) resolveBMC(id string) (*bmcTarget, error) {
	var kind, addr, user, passEnc, protocol, proxy string
	var port int
	if err := s.db.QueryRow(`SELECT kind,ipmi_address,ipmi_port,ipmi_user,ipmi_pass_enc,ipmi_protocol,ipmi_proxy_id FROM devices WHERE id=?`, id).
		Scan(&kind, &addr, &port, &user, &passEnc, &protocol, &proxy); err != nil {
		return nil, err
	}
	pass, _ := s.decrypt(passEnc)
	t := &bmcTarget{params: map[string]any{"address": addr, "port": port, "username": user, "password": pass, "protocol": protocol}}
	if kind == "bmc" {
		if proxy == "" {
			return nil, errStatus(400, "no proxy agent configured for this BMC")
		}
		t.proxy = proxy
		if addr == "" {
			t.params["protocol"] = "local"
		}
		return t, nil
	}
	// host device: in-band local IPMI through its own agent
	t.proxy = id
	if addr == "" {
		t.params["protocol"] = "local"
	}
	return t, nil
}

var ipmiOps = map[string]struct{ method, perm string }{
	"probe":   {"ipmi.probe", "ipmi.view"},
	"power":   {"ipmi.power", "ipmi.view"}, // upgraded below for actions
	"sensors": {"ipmi.sensors", "ipmi.view"},
	"sel":     {"ipmi.sel", "ipmi.view"},
	"fru":     {"ipmi.fru", "ipmi.view"},
	"bootdev": {"ipmi.bootdev", "ipmi.power"},
	"raw":     {"ipmi.raw", "ipmi.console"},
}

func (s *Server) handleIPMI(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, op := r.PathValue("id"), r.PathValue("op")
	o, ok := ipmiOps[op]
	if !ok {
		return errStatus(400, "unknown IPMI operation")
	}
	var req map[string]any
	readJSON(r, &req)
	if req == nil {
		req = map[string]any{}
	}
	perm := o.perm
	if op == "power" {
		if a, _ := req["action"].(string); a != "" && a != "status" {
			perm = "ipmi.power"
		}
	}
	if op == "sel" {
		if c, _ := req["clear"].(bool); c {
			perm = "ipmi.manage"
		}
	}
	if !s.canDevice(p, perm, id) {
		return errForbidden
	}
	t, err := s.resolveBMC(id)
	if err != nil {
		return err
	}
	for k, v := range req {
		if k != "address" && k != "username" && k != "password" && k != "port" {
			t.params[k] = v
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res, err := s.hub.Call(ctx, t.proxy, o.method, t.params)
	if perm != "ipmi.view" {
		s.audit(r, p, "ipmi."+op, id, req)
	}
	if err != nil {
		return err
	}
	if op == "power" {
		var pr struct {
			State string `json:"state"`
		}
		if json.Unmarshal(res, &pr) == nil && pr.State != "" {
			s.db.Exec(`UPDATE devices SET ipmi_state=?, last_seen=? WHERE id=? AND kind='bmc'`, pr.State, now(), id)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(res)
	return nil
}

func (s *Server) handleSOLWS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.resolveBMC(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	q := r.URL.Query()
	t.params["cols"], _ = strconv.Atoi(q.Get("cols"))
	t.params["rows"], _ = strconv.Atoi(q.Get("rows"))
	s.relayStream(w, r, "ipmi.console", "ipmi.sol", t.params, t.proxy, "ipmi.sol", "")
}

// pollBMC refreshes a BMC's power state (used for online status).
func (s *Server) pollBMC(id string) {
	t, err := s.resolveBMC(id)
	if err != nil || !s.hub.Online(t.proxy) {
		return
	}
	t.params["action"] = "status"
	ctx, cancel := ctxTimeout(60)
	defer cancel()
	res, err := s.hub.Call(ctx, t.proxy, "ipmi.power", t.params)
	if err != nil {
		s.db.Exec(`UPDATE devices SET ipmi_state='' WHERE id=?`, id)
		return
	}
	var pr struct {
		State    string `json:"state"`
		Protocol string `json:"protocol"`
	}
	json.Unmarshal(res, &pr)
	s.db.Exec(`UPDATE devices SET ipmi_state=?, last_seen=?, transport=? WHERE id=?`, pr.State, now(), pr.Protocol, id)
	s.events.publish(Event{Type: "device.updated", DeviceID: id})
}

func (s *Server) bmcPollLoop() {
	time.Sleep(20 * time.Second)
	for {
		rows, err := s.db.Query(`SELECT id FROM devices WHERE kind='bmc'`)
		if err == nil {
			var ids []string
			for rows.Next() {
				var id string
				rows.Scan(&id)
				ids = append(ids, id)
			}
			rows.Close()
			for _, id := range ids {
				s.pollBMC(id)
			}
		}
		time.Sleep(5 * time.Minute)
	}
}

// ---------- bulk ----------

func (s *Server) handleBulkDevices(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		DeviceIDs []string `json:"device_ids"`
		Action    string   `json:"action"`
		GroupID   int64    `json:"group_id"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	results := map[string]string{}
	for _, id := range req.DeviceIDs {
		var err error
		switch req.Action {
		case "add_group", "remove_group":
			if !s.canDevice(p, "devices.edit", id) {
				err = errForbidden
				break
			}
			if req.Action == "add_group" {
				_, err = s.db.Exec(`INSERT OR IGNORE INTO device_group_members(device_id,group_id) VALUES(?,?)`, id, req.GroupID)
			} else {
				_, err = s.db.Exec(`DELETE FROM device_group_members WHERE device_id=? AND group_id=?`, id, req.GroupID)
			}
		case "delete":
			if !s.canDevice(p, "devices.delete", id) {
				err = errForbidden
				break
			}
			s.deleteDevice(id)
		case "update_agent", "restart_agent":
			if !s.canDevice(p, "agent.manage", id) {
				err = errForbidden
				break
			}
			a := strings.TrimSuffix(req.Action, "_agent")
			go s.agentAction(id, a)
		default:
			return errStatus(400, "unknown action")
		}
		if err != nil {
			results[id] = err.Error()
		} else {
			results[id] = "ok"
		}
	}
	s.groupCache.Store((*groupInfo)(nil))
	s.invalidatePrincipals()
	s.hub.pushPolicy(req.DeviceIDs...)
	s.audit(r, p, "device.bulk."+req.Action, strings.Join(req.DeviceIDs, ","), req.GroupID)
	writeJSON(w, results)
	return nil
}

// ---------- groups & policy ----------

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT g.id,g.name,g.kind,g.description,COALESCE(g.parent_id,0),g.policy,g.color,g.auto_kind,(SELECT COUNT(*) FROM device_group_members m WHERE m.group_id=g.id) FROM device_groups g ORDER BY g.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, parent int64
		var n int
		var name, kind, desc, pol, color, auto string
		rows.Scan(&id, &name, &kind, &desc, &parent, &pol, &color, &auto, &n)
		out = append(out, map[string]any{"id": id, "name": name, "kind": kind, "description": desc, "parent_id": parent, "policy": json.RawMessage(pol), "color": color, "auto_kind": auto, "count": n})
	}
	writeJSON(w, out)
	return nil
}

type groupReq struct {
	Name        string      `json:"name"`
	Kind        string      `json:"kind"`
	Description string      `json:"description"`
	ParentID    int64       `json:"parent_id"`
	Policy      groupPolicy `json:"policy"`
	Color       string      `json:"color"`
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req groupReq
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Name == "" {
		return errStatus(400, "name required")
	}
	if req.Kind == "" {
		req.Kind = "custom"
	}
	var parent any
	if req.ParentID > 0 {
		parent = req.ParentID
	}
	res, err := s.db.Exec(`INSERT INTO device_groups(name,kind,description,parent_id,policy,color) VALUES(?,?,?,?,?,?)`, req.Name, req.Kind, req.Description, parent, jsonStr(req.Policy), req.Color)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	s.groupCache.Store((*groupInfo)(nil))
	s.audit(r, p, "group.create", req.Name, req)
	writeJSON(w, map[string]int64{"id": id})
	return nil
}

func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var req groupReq
	if err := readJSON(r, &req); err != nil {
		return err
	}
	var parent any
	if req.ParentID > 0 && req.ParentID != id {
		for _, d := range s.groupDescendants(id) {
			if d == req.ParentID {
				return errStatus(400, "cannot nest a group inside its own subgroup")
			}
		}
		parent = req.ParentID
	}
	if _, err := s.db.Exec(`UPDATE device_groups SET name=?, kind=?, description=?, parent_id=?, policy=?, color=? WHERE id=?`, req.Name, req.Kind, req.Description, parent, jsonStr(req.Policy), req.Color, id); err != nil {
		return err
	}
	s.groupCache.Store((*groupInfo)(nil))
	s.invalidatePrincipals()
	s.hub.pushPolicy()
	s.audit(r, p, "group.update", req.Name, req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	s.db.Exec(`DELETE FROM device_groups WHERE id=?`, id)
	s.groupCache.Store((*groupInfo)(nil))
	s.invalidatePrincipals()
	s.hub.pushPolicy()
	s.audit(r, p, "group.delete", id, nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleGetDefaultPolicy(w http.ResponseWriter, r *http.Request, p *Principal) error {
	writeJSON(w, s.defaultPolicy())
	return nil
}

func (s *Server) handlePutDefaultPolicy(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req groupPolicy
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.MetricsInterval < 5 {
		req.MetricsInterval = 15
	}
	if req.InventoryInterval < 60 {
		req.InventoryInterval = 3600
	}
	s.setSetting("policy_default", req)
	s.hub.pushPolicy()
	s.audit(r, p, "policy.default", "", req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- meta / dashboard ----------

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request, p *Principal) error {
	feats := []map[string]string{}
	for _, f := range proto.AllFeatures {
		feats = append(feats, map[string]string{"key": f, "desc": proto.FeatureInfo[f]})
	}
	writeJSON(w, map[string]any{
		"permissions": Permissions,
		"features":    feats,
		"version":     Version,
		"public_url":  s.cfg.PublicURL,
		"all_urls":    s.allURLs(),
		"tls_mode":    s.cfg.TLSMode,
		"cert_pin":    s.certPin,
		"local_urls":  s.cfg.LocalURLs,
		"metrics":     alertMetrics,
	})
	return nil
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,kind,last_seen,ipmi_state,latest,name FROM devices`)
	if err != nil {
		return err
	}
	type top struct {
		ID   string  `json:"id"`
		Name string  `json:"name"`
		CPU  float64 `json:"cpu"`
		Mem  float64 `json:"mem"`
		Disk float64 `json:"disk"`
	}
	byKind := map[string]map[string]int{}
	var tops []top
	total, online := 0, 0
	visible := map[string]bool{}
	for rows.Next() {
		var id, kind, st, latest, name string
		var ls int64
		rows.Scan(&id, &kind, &ls, &st, &latest, &name)
		if !s.canDevice(p, "devices.view", id) {
			continue
		}
		visible[id] = true
		if byKind[kind] == nil {
			byKind[kind] = map[string]int{}
		}
		on := false
		if kind == "bmc" {
			on = st != "" && ls > now()-900
		} else {
			on = s.hub.Online(id)
		}
		total++
		byKind[kind]["total"]++
		if on {
			online++
			byKind[kind]["online"]++
			var m struct {
				CPU  float64 `json:"cpu"`
				Mem  float64 `json:"mem_pct"`
				Disk float64 `json:"disk_pct"`
			}
			if json.Unmarshal([]byte(latest), &m) == nil && kind != "bmc" {
				tops = append(tops, top{id, name, m.CPU, m.Mem, m.Disk})
			}
		}
	}
	rows.Close()
	sort.Slice(tops, func(i, j int) bool { return tops[i].CPU > tops[j].CPU })
	if len(tops) > 8 {
		tops = tops[:8]
	}
	sev := map[string]int{}
	var recent []map[string]any
	ar, err := s.db.Query(`SELECT a.id,a.device_id,a.severity,a.message,a.opened_at,a.status,COALESCE(d.name,'') FROM alerts a LEFT JOIN devices d ON d.id=a.device_id WHERE a.status<>'resolved' ORDER BY a.opened_at DESC LIMIT 200`)
	if err == nil {
		for ar.Next() {
			var id, opened int64
			var dev, sv, msg, st, name string
			ar.Scan(&id, &dev, &sv, &msg, &opened, &st, &name)
			if !visible[dev] {
				continue
			}
			sev[sv]++
			if len(recent) < 10 {
				recent = append(recent, map[string]any{"id": id, "device_id": dev, "device_name": name, "severity": sv, "message": msg, "opened_at": opened, "status": st})
			}
		}
		ar.Close()
	}
	writeJSON(w, map[string]any{"total": total, "online": online, "by_kind": byKind, "alerts": sev, "recent_alerts": recent, "top_cpu": tops})
	return nil
}

var _ = sql.ErrNoRows
