package server

import (
	"bytes"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

var alertMetrics = []map[string]string{
	{"key": "cpu", "label": "CPU usage", "unit": "%"},
	{"key": "mem", "label": "Memory usage", "unit": "%"},
	{"key": "disk", "label": "Fullest disk", "unit": "%"},
	{"key": "swap", "label": "Swap usage", "unit": "%"},
	{"key": "temp", "label": "Hottest temperature sensor", "unit": "°C"},
	{"key": "load1", "label": "Load average (1m)", "unit": ""},
	{"key": "net_rx", "label": "Network receive", "unit": "Mbit/s"},
	{"key": "net_tx", "label": "Network transmit", "unit": "Mbit/s"},
	{"key": "offline", "label": "Device offline", "unit": "s"},
	{"key": "speed_down", "label": "Speed test download", "unit": "Mbit/s"},
	{"key": "speed_up", "label": "Speed test upload", "unit": "Mbit/s"},
	{"key": "speed_latency", "label": "Speed test latency", "unit": "ms"},
}

type alertRule struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Metric    string  `json:"metric"`
	Op        string  `json:"op"`
	Threshold float64 `json:"threshold"`
	Duration  int64   `json:"duration"`
	Severity  string  `json:"severity"`
	Target    target  `json:"target"`
	Enabled   bool    `json:"enabled"`
	Notify    bool    `json:"notify"`
	ScriptID  int64   `json:"script_id"`
}

type alertEngine struct {
	s      *Server
	mu     sync.Mutex
	rules  []alertRule
	loaded time.Time
	breach map[string]time.Time
}

func newAlertEngine(s *Server) *alertEngine {
	return &alertEngine{s: s, breach: map[string]time.Time{}}
}

func (e *alertEngine) invalidate() {
	e.mu.Lock()
	e.loaded = time.Time{}
	e.mu.Unlock()
}

func (e *alertEngine) getRules() []alertRule {
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Since(e.loaded) < 30*time.Second {
		return e.rules
	}
	e.rules = nil
	rows, err := e.s.db.Query(`SELECT id,name,metric,op,threshold,duration,severity,target,enabled,notify,COALESCE(script_id,0) FROM alert_rules WHERE enabled=1`)
	if err == nil {
		for rows.Next() {
			var r alertRule
			var tj string
			var en, no int
			rows.Scan(&r.ID, &r.Name, &r.Metric, &r.Op, &r.Threshold, &r.Duration, &r.Severity, &tj, &en, &no, &r.ScriptID)
			json.Unmarshal([]byte(tj), &r.Target)
			r.Enabled, r.Notify = en == 1, no == 1
			e.rules = append(e.rules, r)
		}
		rows.Close()
	}
	e.loaded = time.Now()
	return e.rules
}

func (e *alertEngine) applies(r alertRule, deviceID string) bool {
	if r.Target.All || (len(r.Target.Devices) == 0 && len(r.Target.Groups) == 0) {
		return true
	}
	for _, d := range r.Target.Devices {
		if d == deviceID {
			return true
		}
	}
	gs := e.s.deviceGroups(deviceID)
	for _, g := range r.Target.Groups {
		if gs[g] {
			return true
		}
	}
	return false
}

func cmp(op string, v, t float64) bool {
	switch op {
	case "<":
		return v < t
	case "<=":
		return v <= t
	case ">=":
		return v >= t
	case "=":
		return v == t
	default:
		return v > t
	}
}

func (e *alertEngine) check(r alertRule, deviceID string, value float64, breached bool) {
	key := fmt.Sprintf("%d|%s", r.ID, deviceID)
	e.mu.Lock()
	first, had := e.breach[key]
	if breached && !had {
		e.breach[key] = time.Now()
		first = time.Now()
	}
	if !breached {
		delete(e.breach, key)
	}
	e.mu.Unlock()
	var openID int64
	e.s.db.QueryRow(`SELECT id FROM alerts WHERE rule_id=? AND device_id=? AND status<>'resolved'`, r.ID, deviceID).Scan(&openID)
	if breached && openID == 0 && time.Since(first) >= time.Duration(r.Duration)*time.Second {
		e.fire(r, deviceID, value)
	} else if !breached && openID != 0 {
		e.resolve(r, openID, deviceID, value)
	}
}

func (e *alertEngine) deviceName(id string) string {
	var n string
	e.s.db.QueryRow(`SELECT name FROM devices WHERE id=?`, id).Scan(&n)
	if n == "" {
		return id
	}
	return n
}

func metricLabel(k string) (string, string) {
	for _, m := range alertMetrics {
		if m["key"] == k {
			return m["label"], m["unit"]
		}
	}
	return k, ""
}

func (e *alertEngine) fire(r alertRule, deviceID string, value float64) {
	label, unit := metricLabel(r.Metric)
	msg := fmt.Sprintf("%s: %s is %.1f%s (%s %.1f%s)", r.Name, label, value, unit, r.Op, r.Threshold, unit)
	if r.Metric == "offline" {
		msg = fmt.Sprintf("%s: device offline for more than %s", r.Name, time.Duration(r.Duration)*time.Second)
	}
	res, err := e.s.db.Exec(`INSERT INTO alerts(rule_id,device_id,status,severity,message,value,opened_at) VALUES(?,?,?,?,?,?,?)`, r.ID, deviceID, "open", r.Severity, msg, value, now())
	if err != nil {
		return
	}
	id, _ := res.LastInsertId()
	e.s.events.publish(Event{Type: "alert.open", DeviceID: deviceID, Data: map[string]any{"id": id, "message": msg, "severity": r.Severity}})
	if r.Notify {
		go e.s.notify(fmt.Sprintf("[%s] %s — %s", strings.ToUpper(r.Severity), e.deviceName(deviceID), msg), deviceID, r.Severity, false)
	}
	if r.ScriptID > 0 && r.Metric != "offline" {
		go e.s.createJob(nil, jobReq{ScriptID: r.ScriptID, Target: target{Devices: []string{deviceID}}}, "alert:"+r.Name)
	}
}

func (e *alertEngine) resolve(r alertRule, id int64, deviceID string, value float64) {
	e.s.db.Exec(`UPDATE alerts SET status='resolved', resolved_at=? WHERE id=?`, now(), id)
	e.s.events.publish(Event{Type: "alert.resolved", DeviceID: deviceID, Data: map[string]any{"id": id}})
	if r.Notify {
		go e.s.notify(fmt.Sprintf("[RESOLVED] %s — %s", e.deviceName(deviceID), r.Name), deviceID, "info", true)
	}
}

func (e *alertEngine) evalMetrics(deviceID string, m *proto.Metrics) {
	vals := map[string]float64{
		"cpu": m.CPU, "mem": m.MemPct, "disk": m.DiskPct, "swap": m.SwapPct, "temp": m.Temp, "load1": m.Load1,
		"net_rx": m.NetRx * 8 / 1e6, "net_tx": m.NetTx * 8 / 1e6,
	}
	for _, r := range e.getRules() {
		v, ok := vals[r.Metric]
		if !ok || !e.applies(r, deviceID) {
			continue
		}
		if r.Metric == "temp" && v == 0 {
			continue
		}
		e.check(r, deviceID, v, cmp(r.Op, v, r.Threshold))
	}
}

func (e *alertEngine) evalSpeedtest(deviceID string, down, up, lat float64) {
	vals := map[string]float64{"speed_down": down, "speed_up": up, "speed_latency": lat}
	for _, r := range e.getRules() {
		v, ok := vals[r.Metric]
		if !ok || !e.applies(r, deviceID) {
			continue
		}
		rr := r
		rr.Duration = 0
		e.check(rr, deviceID, v, cmp(r.Op, v, r.Threshold))
	}
}

func (e *alertEngine) offlineLoop() {
	time.Sleep(2 * time.Minute) // let agents reconnect after a server restart
	for range time.Tick(30 * time.Second) {
		var rules []alertRule
		for _, r := range e.getRules() {
			if r.Metric == "offline" {
				rules = append(rules, r)
			}
		}
		if len(rules) == 0 {
			continue
		}
		rows, err := e.s.db.Query(`SELECT id,kind,last_seen,ipmi_state FROM devices`)
		if err != nil {
			continue
		}
		type dv struct {
			id, kind, st string
			ls           int64
		}
		var ds []dv
		for rows.Next() {
			var d dv
			rows.Scan(&d.id, &d.kind, &d.ls, &d.st)
			ds = append(ds, d)
		}
		rows.Close()
		for _, d := range ds {
			online := e.s.hub.Online(d.id)
			if d.kind == "bmc" {
				online = d.st != "" && d.ls > now()-900
			}
			for _, r := range rules {
				if !e.applies(r, d.id) {
					continue
				}
				off := float64(now() - d.ls)
				e.check(r, d.id, off, !online)
			}
		}
	}
}

// ---------- notifications ----------

type notifySettings struct {
	Webhooks []struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		Format string `json:"format"` // generic | slack | discord | teams | ntfy
	} `json:"webhooks"`
	Email struct {
		Enabled  bool   `json:"enabled"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"` // encrypted
		From     string `json:"from"`
		To       string `json:"to"`
		Security string `json:"security"` // starttls | tls | none
	} `json:"email"`
	MinSeverity string `json:"min_severity"` // info | warning | critical
}

var sevRank = map[string]int{"info": 0, "warning": 1, "critical": 2}

func (s *Server) notify(text, deviceID, severity string, resolved bool) error {
	var n notifySettings
	s.getSetting("notifications", &n)
	if !resolved && sevRank[severity] < sevRank[n.MinSeverity] {
		return nil
	}
	link := s.cfg.PublicURL + "/#/devices/" + deviceID
	var lastErr error
	client := &http.Client{Timeout: 15 * time.Second}
	for _, wh := range n.Webhooks {
		var body any
		switch wh.Format {
		case "slack":
			body = map[string]string{"text": text + "\n" + link}
		case "discord":
			body = map[string]string{"content": text + "\n" + link}
		case "teams":
			body = map[string]any{"@type": "MessageCard", "@context": "http://schema.org/extensions", "summary": text, "text": text + "<br>" + link}
		case "ntfy":
			req, _ := http.NewRequest("POST", wh.URL, strings.NewReader(text))
			req.Header.Set("Title", "PoskillRMM")
			req.Header.Set("Click", link)
			if resp, err := client.Do(req); err != nil {
				lastErr = err
			} else {
				resp.Body.Close()
			}
			continue
		default:
			body = map[string]any{"text": text, "device_id": deviceID, "severity": severity, "resolved": resolved, "url": link, "ts": now()}
		}
		b, _ := json.Marshal(body)
		resp, err := client.Post(wh.URL, "application/json", bytes.NewReader(b))
		if err != nil {
			lastErr = err
			log.Printf("webhook %s: %v", wh.Name, err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("webhook %s: %s", wh.Name, resp.Status)
		}
	}
	if n.Email.Enabled && n.Email.Host != "" && n.Email.To != "" {
		pass, _ := s.decrypt(n.Email.Password)
		if err := sendMail(n.Email.Host, n.Email.Port, n.Email.Security, n.Email.Username, pass, n.Email.From, strings.Split(n.Email.To, ","), text, text+"\n\n"+link); err != nil {
			lastErr = err
			log.Printf("email notification: %v", err)
		}
	}
	return lastErr
}

func sendMail(host string, port int, security, user, pass, from string, to []string, subject, body string) error {
	if port == 0 {
		port = 587
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	for i := range to {
		to[i] = strings.TrimSpace(to[i])
	}
	msg := "From: " + from + "\r\nTo: " + strings.Join(to, ", ") + "\r\nSubject: " + subject + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body
	var c *smtp.Client
	var err error
	if security == "tls" {
		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: host})
		if err != nil {
			return err
		}
		c, err = smtp.NewClient(conn, host)
		if err != nil {
			return err
		}
	} else {
		c, err = smtp.Dial(addr)
		if err != nil {
			return err
		}
		if security != "none" {
			if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
				return err
			}
		}
	}
	defer c.Close()
	if user != "" {
		if err := c.Auth(smtp.PlainAuth("", user, pass, host)); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, t := range to {
		if err := c.Rcpt(t); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	w.Write([]byte(msg))
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// ---------- alert API ----------

func (s *Server) handleListAlerts(w http.ResponseWriter, r *http.Request, p *Principal) error {
	if !p.CanAny("alerts.view") {
		return errForbidden
	}
	status := r.URL.Query().Get("status")
	q := `SELECT a.id,COALESCE(a.rule_id,0),a.device_id,COALESCE(d.name,a.device_id),a.status,a.severity,a.message,COALESCE(a.value,0),a.opened_at,a.resolved_at,a.acked_by FROM alerts a LEFT JOIN devices d ON d.id=a.device_id`
	args := []any{}
	if status == "active" || status == "" {
		q += ` WHERE a.status<>'resolved'`
	} else if status != "all" {
		q += ` WHERE a.status=?`
		args = append(args, status)
	}
	if dev := r.URL.Query().Get("device"); dev != "" {
		if strings.Contains(q, "WHERE") {
			q += ` AND a.device_id=?`
		} else {
			q += ` WHERE a.device_id=?`
		}
		args = append(args, dev)
	}
	q += ` ORDER BY a.opened_at DESC LIMIT 500`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, rid, op, res int64
		var dev, name, st, sev, msg, ack string
		var val float64
		rows.Scan(&id, &rid, &dev, &name, &st, &sev, &msg, &val, &op, &res, &ack)
		if !s.canDevice(p, "alerts.view", dev) {
			continue
		}
		out = append(out, map[string]any{"id": id, "rule_id": rid, "device_id": dev, "device_name": name, "status": st, "severity": sev, "message": msg, "value": val, "opened_at": op, "resolved_at": res, "acked_by": ack})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleAlertAction(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, action := r.PathValue("id"), r.PathValue("action")
	var dev string
	if err := s.db.QueryRow(`SELECT device_id FROM alerts WHERE id=?`, id).Scan(&dev); err != nil {
		return err
	}
	if !s.canDevice(p, "alerts.ack", dev) {
		return errForbidden
	}
	switch action {
	case "ack":
		s.db.Exec(`UPDATE alerts SET status='ack', acked_by=? WHERE id=? AND status='open'`, p.Username, id)
	case "resolve":
		s.db.Exec(`UPDATE alerts SET status='resolved', resolved_at=?, acked_by=? WHERE id=?`, now(), p.Username, id)
	default:
		return errStatus(400, "unknown action")
	}
	s.audit(r, p, "alert."+action, id, nil)
	s.events.publish(Event{Type: "alert." + action, DeviceID: dev})
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,name,metric,op,threshold,duration,severity,target,enabled,notify,COALESCE(script_id,0) FROM alert_rules ORDER BY name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []alertRule{}
	for rows.Next() {
		var a alertRule
		var tj string
		var en, no int
		rows.Scan(&a.ID, &a.Name, &a.Metric, &a.Op, &a.Threshold, &a.Duration, &a.Severity, &tj, &en, &no, &a.ScriptID)
		json.Unmarshal([]byte(tj), &a.Target)
		a.Enabled, a.Notify = en == 1, no == 1
		out = append(out, a)
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleSaveRule(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var a alertRule
	if err := readJSON(r, &a); err != nil {
		return err
	}
	valid := false
	for _, m := range alertMetrics {
		if m["key"] == a.Metric {
			valid = true
		}
	}
	if !valid || a.Name == "" {
		return errStatus(400, "name and a valid metric are required")
	}
	if a.Severity == "" {
		a.Severity = "warning"
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	var sid any
	if a.ScriptID > 0 {
		sid = a.ScriptID
	}
	var err error
	if id := r.PathValue("id"); id != "" {
		_, err = s.db.Exec(`UPDATE alert_rules SET name=?,metric=?,op=?,threshold=?,duration=?,severity=?,target=?,enabled=?,notify=?,script_id=? WHERE id=?`,
			a.Name, a.Metric, a.Op, a.Threshold, a.Duration, a.Severity, jsonStr(a.Target), b2i(a.Enabled), b2i(a.Notify), sid, id)
	} else {
		_, err = s.db.Exec(`INSERT INTO alert_rules(name,metric,op,threshold,duration,severity,target,enabled,notify,script_id) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			a.Name, a.Metric, a.Op, a.Threshold, a.Duration, a.Severity, jsonStr(a.Target), b2i(a.Enabled), b2i(a.Notify), sid)
	}
	if err != nil {
		return err
	}
	s.alerts.invalidate()
	s.audit(r, p, "alertrule.save", a.Name, a)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`DELETE FROM alert_rules WHERE id=?`, r.PathValue("id"))
	s.alerts.invalidate()
	s.audit(r, p, "alertrule.delete", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

var _ = sql.ErrNoRows
