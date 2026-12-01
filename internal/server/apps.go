package server

import (
	"crypto/rand"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

var appIDs = map[string]bool{"vnc": true, "ssh": true, "ipmitool": true, "smartmontools": true, "iperf3": true}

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
	if app == "vnc" {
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
	var port int
	var enc string
	s.db.QueryRow(`SELECT vnc_port, vnc_pass_enc FROM devices WHERE id=?`, id).Scan(&port, &enc)
	pass, _ := s.decrypt(enc)
	writeJSON(w, map[string]any{"configured": port > 0, "port": port, "password": pass})
	return nil
}

var _ = strings.TrimSpace
