package server

import (
	"crypto/rand"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

var appIDs = map[string]bool{"vnc": true, "vdesktop": true, "ssh": true, "ipmitool": true, "smartmontools": true, "iperf3": true}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func vncPassword() string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

// installApp runs a quick-install on a device and records VNC credentials.
func (s *Server) installApp(deviceID, app string) (map[string]any, error) {
	if !appIDs[app] {
		return nil, errStatus(400, "unknown app")
	}
	params := map[string]any{"app": app}
	pass := ""
	if app == "vnc" || app == "vdesktop" {
		pass = vncPassword()
		params["password"] = pass
	}
	ctx, cancel := ctxTimeout(1900)
	defer cancel()
	raw, err := s.hub.Call(ctx, deviceID, "apps.install", params)
	if err != nil {
		return nil, err
	}
	res := map[string]any{}
	json.Unmarshal(raw, &res)
	if ok, _ := res["ok"].(bool); ok && app == "vnc" {
		port := 5900
		if p, ok := res["port"].(float64); ok {
			port = int(p)
		}
		s.db.Exec(`UPDATE devices SET vnc_port=?, vnc_pass_enc=? WHERE id=?`, port, s.encrypt(pass), deviceID)
	}
	if ok, _ := res["ok"].(bool); ok && app == "vdesktop" {
		port, _ := res["port"].(float64)
		s.db.Exec(`UPDATE devices SET vdesk_port=?, vdesk_pass_enc=? WHERE id=?`, int(port), s.encrypt(pass), deviceID)
	}
	s.events.publish(Event{Type: "app.installed", DeviceID: deviceID, Data: res})
	return res, nil
}

// runPendingApps installs apps requested by the enrollment token, once.
func (s *Server) runPendingApps(deviceID string) {
	var appsJ string
	if s.db.QueryRow(`SELECT pending_apps FROM devices WHERE id=?`, deviceID).Scan(&appsJ) != nil {
		return
	}
	var apps []string
	json.Unmarshal([]byte(appsJ), &apps)
	if len(apps) == 0 {
		return
	}
	s.db.Exec(`UPDATE devices SET pending_apps='[]' WHERE id=?`, deviceID)
	time.Sleep(5 * time.Second)
	for _, a := range apps {
		res, err := s.installApp(deviceID, a)
		msg := "ok"
		if err != nil {
			msg = err.Error()
		} else if e, _ := res["error"].(string); e != "" {
			msg = e
		}
		log.Printf("device %s: enrollment app %s: %s", deviceID, a, msg)
		s.audit(nil, nil, "app.install.enroll", deviceID, map[string]string{"app": a, "result": msg})
	}
}

func (s *Server) handleAppInstall(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, app := r.PathValue("id"), r.PathValue("app")
	if !s.canDevice(p, "software.manage", id) {
		return errForbidden
	}
	s.audit(r, p, "app.install", id, app)
	if wantsAsync(r) {
		writeJSON(w, map[string]string{"task": s.startTask(p, func() (any, error) { return s.installApp(id, app) })})
		return nil
	}
	res, err := s.installApp(id, app)
	if err != nil {
		return err
	}
	writeJSON(w, res)
	return nil
}

// handleVNCInfo returns the stored VNC port/password for the Remote access tab.
func (s *Server) handleVNCInfo(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "tunnel.use", id) {
		return errForbidden
	}
	var port, vport int
	var enc, venc string
	s.db.QueryRow(`SELECT vnc_port, vnc_pass_enc, vdesk_port, vdesk_pass_enc FROM devices WHERE id=?`, id).Scan(&port, &enc, &vport, &venc)
	pass, _ := s.decrypt(enc)
	vpass, _ := s.decrypt(venc)
	writeJSON(w, map[string]any{"configured": port > 0, "port": port, "password": pass,
		"vdesktop": map[string]any{"configured": vport > 0, "port": vport, "password": vpass}})
	return nil
}

func (s *Server) handleAppRemove(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, app := r.PathValue("id"), r.PathValue("app")
	if !s.canDevice(p, "software.manage", id) {
		return errForbidden
	}
	ctx, cancel := ctxTimeout(120)
	defer cancel()
	raw, err := s.hub.Call(ctx, id, "apps.remove", map[string]string{"app": app})
	s.audit(r, p, "app.remove", id, app)
	if err != nil {
		return err
	}
	switch app {
	case "vdesktop":
		s.db.Exec(`UPDATE devices SET vdesk_port=0, vdesk_pass_enc='' WHERE id=?`, id)
	case "vnc":
		s.db.Exec(`UPDATE devices SET vnc_port=0, vnc_pass_enc='' WHERE id=?`, id)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(raw)
	return nil
}

var _ = strings.TrimSpace
