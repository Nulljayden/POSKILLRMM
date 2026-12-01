package server

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nulljayden/poskillrmm/internal/proto"
)

var agentUpgrader = websocket.Upgrader{
	ReadBufferSize:  64 << 10,
	WriteBufferSize: 64 << 10,
	CheckOrigin:     func(r *http.Request) bool { return true }, // agents authenticate with device credentials, not cookies
}

// deviceAuth validates "Authorization: Bearer <deviceID>:<secret>".
func (s *Server) deviceAuth(r *http.Request) (string, bool) {
	h := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, secret, ok := strings.Cut(h, ":")
	if !ok || id == "" || secret == "" {
		return "", false
	}
	var hash string
	if err := s.db.QueryRow(`SELECT secret_hash FROM devices WHERE id=?`, id).Scan(&hash); err != nil || hash == "" {
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(sha256Hex(secret))) != 1 {
		return "", false
	}
	return id, true
}

func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token     string          `json:"token"`
		Inventory proto.Inventory `json:"inventory"`
		Features  []string        `json:"features"`
		Version   string          `json:"version"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if s.limiter.blocked("enroll|" + s.clientIP(r)) {
		writeErr(w, errStatus(429, "too many attempts"))
		return
	}
	var tid int64
	var groupsJ, name, appsJ string
	var exp, maxUses, uses int64
	var revoked int
	err := s.db.QueryRow(`SELECT id,name,group_ids,expires_at,max_uses,uses,revoked,apps FROM enroll_tokens WHERE token=?`, req.Token).
		Scan(&tid, &name, &groupsJ, &exp, &maxUses, &uses, &revoked, &appsJ)
	if err != nil || revoked == 1 || (exp > 0 && exp < now()) || (maxUses > 0 && uses >= maxUses) {
		s.limiter.failed("enroll|" + s.clientIP(r))
		writeErr(w, errStatus(403, "invalid, expired or exhausted enrollment token"))
		return
	}
	inv := req.Inventory
	secret := randToken(32)
	var id string
	// Re-enrolment of the same machine keeps its identity, history and groups.
	if inv.HWUUID != "" {
		s.db.QueryRow(`SELECT id FROM devices WHERE kind<>'bmc' AND json_extract(inventory,'$.hw_uuid')=? AND hostname=? AND json_extract(inventory,'$.container_id')=?`,
			inv.HWUUID, inv.Hostname, inv.ContainerID).Scan(&id)
	}
	if id != "" {
		s.db.Exec(`UPDATE devices SET secret_hash=? WHERE id=?`, sha256Hex(secret), id)
	} else {
		id = randHex(12)
		_, err = s.db.Exec(`INSERT INTO devices(id,name,hostname,kind,os,platform,platform_version,arch,agent_version,features,secret_hash,enrolled_at,inventory) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, inv.Hostname, inv.Hostname, kindOr(inv.Kind), inv.OS, inv.Platform, inv.PlatformVersion, inv.Arch, req.Version, jsonStr(req.Features), sha256Hex(secret), now(), jsonStr(inv))
		if err != nil {
			writeErr(w, err)
			return
		}
		var gids []int64
		json.Unmarshal([]byte(groupsJ), &gids)
		for _, g := range gids {
			s.db.Exec(`INSERT OR IGNORE INTO device_group_members(device_id,group_id) VALUES(?,?)`, id, g)
		}
	}
	s.db.Exec(`UPDATE enroll_tokens SET uses=uses+1 WHERE id=?`, tid)
	if appsJ != "" && appsJ != "[]" && appsJ != "null" {
		s.db.Exec(`UPDATE devices SET pending_apps=? WHERE id=?`, appsJ, id)
	}
	s.updateInventory(id, &inv)
	s.audit(r, nil, "device.enroll", id, map[string]string{"hostname": inv.Hostname, "token": name})
	log.Printf("device enrolled: %s (%s) via token %q", inv.Hostname, id, name)
	writeJSON(w, map[string]string{"device_id": id, "secret": secret})
}

func kindOr(k string) string {
	if k == "" {
		return "host"
	}
	return k
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	ws, err := agentUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(32 << 20)
	ws.SetReadDeadline(time.Now().Add(30 * time.Second))
	var hello proto.Msg
	if err := ws.ReadJSON(&hello); err != nil || hello.Type != proto.TypeHello {
		return
	}
	c, err := s.hub.onHello(id, "wss", hello.Data)
	if err != nil {
		return
	}
	defer s.hub.unregister(c)
	// writer
	go func() {
		for {
			select {
			case <-c.done:
				ws.Close()
				return
			case m := <-c.out:
				ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if err := ws.WriteJSON(m); err != nil {
					ws.Close()
					return
				}
			}
		}
	}()
	ws.SetPingHandler(func(d string) error {
		ws.SetReadDeadline(time.Now().Add(120 * time.Second))
		c.lastSeen.Store(time.Now().Unix())
		return ws.WriteControl(websocket.PongMessage, []byte(d), time.Now().Add(5*time.Second))
	})
	for {
		ws.SetReadDeadline(time.Now().Add(120 * time.Second))
		var m proto.Msg
		if err := ws.ReadJSON(&m); err != nil {
			return
		}
		s.hub.handleMsg(c, m)
	}
}

// ---- HTTPS long-poll fallback ----

func (s *Server) handlePollHello(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	var m proto.Msg
	if err := readJSON(r, &m); err != nil || m.Type != proto.TypeHello {
		http.Error(w, "bad hello", 400)
		return
	}
	if _, err := s.hub.onHello(id, "https", m.Data); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handlePoll(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	c := s.hub.Get(id)
	if c == nil || c.Transport != "https" {
		http.Error(w, "no session, send hello", 409)
		return
	}
	c.lastSeen.Store(time.Now().Unix())
	var msgs []proto.Msg
	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	select {
	case m := <-c.out:
		msgs = append(msgs, m)
	drain:
		for len(msgs) < 100 {
			select {
			case m := <-c.out:
				msgs = append(msgs, m)
			default:
				break drain
			}
		}
	case <-timer.C:
	case <-c.done:
		http.Error(w, "replaced", 409)
		return
	case <-r.Context().Done():
		return
	}
	c.lastSeen.Store(time.Now().Unix())
	if msgs == nil {
		msgs = []proto.Msg{}
	}
	writeJSON(w, msgs)
}

func (s *Server) handlePollPush(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	c := s.hub.Get(id)
	if c == nil {
		http.Error(w, "no session", 409)
		return
	}
	var msgs []proto.Msg
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&msgs); err != nil {
		http.Error(w, "bad body", 400)
		return
	}
	for _, m := range msgs {
		s.hub.handleMsg(c, m)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---- stream dial-back ----

func (s *Server) handleAgentStreamWS(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	sid := r.URL.Query().Get("sid")
	if _, ok := s.hub.streams.Load(sid); !ok {
		http.Error(w, "unknown stream", 404)
		return
	}
	ws, err := agentUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	if !s.hub.deliverStream(sid, id, proto.NewWSFrameConn(ws)) {
		ws.Close()
	}
}

func (s *Server) handleAgentStreamDown(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	sid := r.URL.Query().Get("sid")
	if _, ok := s.hub.streams.Load(sid); !ok {
		http.Error(w, "unknown stream", 404)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	hs := &httpStream{sid: sid, deviceID: id, down: w, flusher: fl, done: make(chan struct{}), paired: make(chan struct{})}
	s.hub.hstreams.Store(sid, hs)
	defer s.hub.hstreams.Delete(sid)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	fl.Flush()
	paired := hs.paired
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-hs.done:
			return
		case <-r.Context().Done():
			hs.Close()
			return
		case <-paired:
			t.Stop()
			paired = nil
		case <-t.C:
			if paired != nil {
				return // never paired
			}
		}
	}
}

func (s *Server) handleAgentStreamUp(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	sid := r.URL.Query().Get("sid")
	v, ok := s.hub.hstreams.Load(sid)
	if !ok {
		http.Error(w, "unknown stream", 404)
		return
	}
	hs := v.(*httpStream)
	if hs.deviceID != id {
		http.Error(w, "forbidden", 403)
		return
	}
	hs.upBody = r.Body
	close(hs.paired)
	if !s.hub.deliverStream(sid, id, hs) {
		hs.Close()
		return
	}
	select {
	case <-hs.done:
	case <-r.Context().Done():
		hs.Close()
	}
}

// ---- speed test endpoints (agent-authenticated to prevent abuse) ----

var zeroChunk = make([]byte, 256<<10)

func (s *Server) handleSpeedDown(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.deviceAuth(r); !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	n, _ := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
	if n > 200<<20 {
		n = 200 << 20
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	w.Header().Set("Cache-Control", "no-store")
	for n > 0 {
		c := int64(len(zeroChunk))
		if c > n {
			c = n
		}
		if _, err := w.Write(zeroChunk[:c]); err != nil {
			return
		}
		n -= c
	}
}

func (s *Server) handleSpeedUp(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.deviceAuth(r); !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, 200<<20))
	writeJSON(w, map[string]int64{"bytes": n})
}

func (s *Server) handleAgentUpdateBinary(w http.ResponseWriter, r *http.Request) {
	id, ok := s.deviceAuth(r)
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	var osName, arch, featJ string
	s.db.QueryRow(`SELECT os,arch,features FROM devices WHERE id=?`, id).Scan(&osName, &arch, &featJ)
	var feats []string
	json.Unmarshal([]byte(featJ), &feats)
	b, err := s.builder.Build(r.Context(), BuildSpec{OS: osName, Arch: arch, Features: feats})
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.ServeFile(w, r, b.Path)
}

// ---- inventory & policy ----

func (s *Server) updateInventory(id string, inv *proto.Inventory) {
	if inv == nil || inv.Hostname == "" {
		return
	}
	kind := kindOr(inv.Kind)
	s.db.Exec(`UPDATE devices SET hostname=?, kind=?, os=?, platform=?, platform_version=?, arch=?, inventory=? WHERE id=?`,
		inv.Hostname, kind, inv.OS, inv.Platform, inv.PlatformVersion, inv.Arch, jsonStr(inv), id)
	// keep the device in the matching automatic kind group (IPMI / Host OS / VMs / Containers)
	s.db.Exec(`DELETE FROM device_group_members WHERE device_id=? AND group_id IN (SELECT id FROM device_groups WHERE auto_kind<>'' AND auto_kind<>?)`, id, kind)
	s.db.Exec(`INSERT OR IGNORE INTO device_group_members(device_id,group_id) SELECT ?, id FROM device_groups WHERE auto_kind=?`, id, kind)
	s.groupCache.Store((*groupInfo)(nil))
	s.scheduleRelink()
}

var relinkMu sync.Mutex
var relinkPending bool

// scheduleRelink debounces automatic VM/container -> host parent linking.
func (s *Server) scheduleRelink() {
	relinkMu.Lock()
	defer relinkMu.Unlock()
	if relinkPending {
		return
	}
	relinkPending = true
	time.AfterFunc(3*time.Second, func() {
		relinkMu.Lock()
		relinkPending = false
		relinkMu.Unlock()
		s.relinkParents()
	})
}

// relinkParents matches guests reported by hosts (by MAC, SMBIOS UUID or
// container ID) to enrolled VM / container devices and nests them under the host.
func (s *Server) relinkParents() {
	rows, err := s.db.Query(`SELECT id, kind, inventory, COALESCE(parent_id,''), parent_auto FROM devices WHERE kind<>'bmc'`)
	if err != nil {
		return
	}
	type dev struct {
		id, kind, parent string
		auto             bool
		inv              proto.Inventory
	}
	var devs []dev
	for rows.Next() {
		var d dev
		var invJ string
		var auto int
		rows.Scan(&d.id, &d.kind, &invJ, &d.parent, &auto)
		d.auto = auto == 1
		json.Unmarshal([]byte(invJ), &d.inv)
		devs = append(devs, d)
	}
	rows.Close()
	for _, guest := range devs {
		if guest.kind == "host" || (guest.parent != "" && !guest.auto) {
			continue
		}
		macs := map[string]bool{}
		for _, m := range guest.inv.MACs {
			macs[strings.ToLower(m)] = true
		}
		found := ""
		for _, host := range devs {
			if host.id == guest.id {
				continue
			}
			for _, g := range host.inv.Guests {
				match := false
				if g.UUID != "" && strings.EqualFold(g.UUID, guest.inv.HWUUID) {
					match = true
				}
				for _, m := range g.MACs {
					if macs[strings.ToLower(m)] {
						match = true
					}
				}
				if guest.inv.ContainerID != "" && len(guest.inv.ContainerID) >= 12 && strings.HasPrefix(g.ID, guest.inv.ContainerID) {
					match = true
				}
				if match {
					found = host.id
				}
			}
		}
		if found != "" && found != guest.parent {
			s.db.Exec(`UPDATE devices SET parent_id=?, parent_auto=1 WHERE id=?`, found, guest.id)
		}
	}
}

type groupPolicy struct {
	Features          map[string]bool `json:"features,omitempty"`
	MetricsInterval   int             `json:"metrics_interval,omitempty"`
	InventoryInterval int             `json:"inventory_interval,omitempty"`
	Transport         string          `json:"transport,omitempty"`
	SpeedtestProvider string          `json:"speedtest_provider,omitempty"`
	SpeedtestHours    float64         `json:"speedtest_interval_hours,omitempty"`
}

func (s *Server) defaultPolicy() groupPolicy {
	var p groupPolicy
	s.getSetting("policy_default", &p)
	if p.Features == nil {
		p.Features = map[string]bool{}
	}
	return p
}

// mergedPolicy: defaults, then each group in order. A feature disabled by any
// group stays disabled; the shortest interval wins.
func (s *Server) mergedPolicy(deviceID string) groupPolicy {
	p := s.defaultPolicy()
	gs := s.deviceGroups(deviceID)
	ids := make([]int64, 0, len(gs))
	for id := range gs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, gid := range ids {
		var raw string
		if s.db.QueryRow(`SELECT policy FROM device_groups WHERE id=?`, gid).Scan(&raw) != nil {
			continue
		}
		var g groupPolicy
		json.Unmarshal([]byte(raw), &g)
		for f, on := range g.Features {
			if !on {
				p.Features[f] = false
			}
		}
		if g.MetricsInterval > 0 && (p.MetricsInterval == 0 || g.MetricsInterval < p.MetricsInterval) {
			p.MetricsInterval = g.MetricsInterval
		}
		if g.InventoryInterval > 0 && (p.InventoryInterval == 0 || g.InventoryInterval < p.InventoryInterval) {
			p.InventoryInterval = g.InventoryInterval
		}
		if g.Transport != "" && g.Transport != "auto" {
			p.Transport = g.Transport
		}
		if g.SpeedtestProvider != "" && g.SpeedtestProvider != "auto" {
			p.SpeedtestProvider = g.SpeedtestProvider
		}
		if g.SpeedtestHours > 0 && (p.SpeedtestHours == 0 || g.SpeedtestHours < p.SpeedtestHours) {
			p.SpeedtestHours = g.SpeedtestHours
		}
	}
	return p
}

func (s *Server) effectivePolicy(deviceID string) proto.Policy {
	g := s.mergedPolicy(deviceID)
	return proto.Policy{
		Features:          g.Features,
		MetricsInterval:   g.MetricsInterval,
		InventoryInterval: g.InventoryInterval,
		Transport:         g.Transport,
		SpeedtestProvider: g.SpeedtestProvider,
	}
}

var _ = sql.ErrNoRows
