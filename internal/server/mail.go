package server

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// emailSettings lives in the "notifications" setting under "email".
type emailSettings struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password"` // encrypted at rest
	From        string `json:"from"`
	FromName    string `json:"from_name"`
	To          string `json:"to"`       // always-notify list (comma separated)
	Security    string `json:"security"` // auto | starttls | tls | none
	Auth        string `json:"auth"`     // auto | plain | login | none
	NoResolved  bool   `json:"no_resolved"`
	CooldownMin int    `json:"cooldown_minutes"` // don't re-email the same alert within N minutes (default 15)
	InsecureTLS bool   `json:"insecure_tls"`     // accept a self-signed certificate (LAN relays)
}

type mailMsg struct {
	To         []string
	Subject    string
	Text, HTML string
}

func splitAddrs(s string) []string {
	var out []string
	for _, a := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		if a = strings.TrimSpace(a); a != "" {
			if _, err := mail.ParseAddress(a); err == nil {
				out = append(out, a)
			}
		}
	}
	return out
}

// loginAuth implements the SMTP LOGIN mechanism (Microsoft 365 / Outlook and
// some other servers don't offer PLAIN).
type loginAuth struct {
	user, pass string
	step       int
}

func (a *loginAuth) Start(si *smtp.ServerInfo) (string, []byte, error) {
	if !si.TLS {
		return "", nil, errors.New("refusing to send credentials over an unencrypted connection")
	}
	a.step = 0
	return "LOGIN", nil, nil
}

// Next answers the server's prompts in order (username, then password);
// servers word the prompts differently ("Username:", "User Name", ...).
func (a *loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.user), nil
	case 2:
		return []byte(a.pass), nil
	}
	return nil, fmt.Errorf("unexpected LOGIN challenge %q", from)
}

func encodeQP(s string) string {
	var b bytes.Buffer
	w := quotedprintable.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.String()
}

func (m mailMsg) bytes(from, fromName, to string) []byte {
	var b strings.Builder
	fromHdr := from
	if fromName != "" {
		fromHdr = (&mail.Address{Name: fromName, Address: from}).String()
	}
	domain := "poskillrmm.local"
	if i := strings.LastIndex(from, "@"); i >= 0 {
		domain = from[i+1:]
	}
	boundary := "pr-" + randHex(12)
	hdr := [][2]string{
		{"From", fromHdr},
		{"To", to},
		{"Subject", mime.QEncoding.Encode("utf-8", m.Subject)},
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", "<" + randHex(16) + "@" + domain + ">"},
		{"MIME-Version", "1.0"},
		{"Auto-Submitted", "auto-generated"},
		{"X-Auto-Response-Suppress", "All"},
		{"Content-Type", `multipart/alternative; boundary="` + boundary + `"`},
	}
	for _, h := range hdr {
		b.WriteString(h[0] + ": " + h[1] + "\r\n")
	}
	b.WriteString("\r\n")
	part := func(ct, body string) {
		b.WriteString("--" + boundary + "\r\nContent-Type: " + ct + "; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		b.WriteString(encodeQP(body) + "\r\n")
	}
	part("text/plain", m.Text)
	if m.HTML != "" {
		part("text/html", m.HTML)
	}
	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String())
}

// smtpSend delivers messages over one SMTP session. Each recipient gets their
// own copy so addresses are not disclosed to each other.
func (s *Server) smtpSend(es emailSettings, msgs []mailMsg) error {
	if es.Host == "" || es.From == "" {
		return errors.New("SMTP host and From address are required")
	}
	pass, _ := s.decrypt(es.Password)
	port := es.Port
	sec := es.Security
	if sec == "" {
		sec = "auto"
	}
	if port == 0 {
		port = 587
		if sec == "tls" {
			port = 465
		}
	}
	if sec == "auto" && port == 465 {
		sec = "tls"
	}
	addr := net.JoinHostPort(es.Host, strconv.Itoa(port))
	tlsCfg := &tls.Config{ServerName: es.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: es.InsecureTLS}
	var conn net.Conn
	var err error
	d := &net.Dialer{Timeout: 20 * time.Second}
	if sec == "tls" {
		conn, err = tls.DialWithDialer(d, "tcp", addr, tlsCfg)
	} else {
		conn, err = d.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect %s: %w", addr, err)
	}
	conn.SetDeadline(time.Now().Add(30 * time.Second)) // connect + TLS + login

	c, err := smtp.NewClient(conn, es.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("SMTP greeting: %w", err)
	}
	defer c.Close()
	c.Hello(strings.TrimPrefix(domainOf(s.cfg.PublicURL), "www."))
	if sec != "tls" && sec != "none" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("STARTTLS: %w", err)
			}
		} else if sec == "starttls" {
			return errors.New("server does not offer STARTTLS (try security 'TLS' on port 465)")
		}
	}
	auth := es.Auth
	if auth == "" {
		auth = "auto"
	}
	if es.Username != "" && auth != "none" {
		if auth == "auto" {
			auth = "plain"
			if ok, mechs := c.Extension("AUTH"); ok && !strings.Contains(strings.ToUpper(mechs), "PLAIN") && strings.Contains(strings.ToUpper(mechs), "LOGIN") {
				auth = "login"
			}
		}
		var a smtp.Auth = smtp.PlainAuth("", es.Username, pass, es.Host)
		if auth == "login" {
			a = &loginAuth{user: es.Username, pass: pass}
		}
		if err := c.Auth(a); err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return errors.New("authentication failed: the server did not answer the login (wrong username/password, or try the other authentication method)")
			}
			return fmt.Errorf("authentication failed: %w", err)
		}
	}
	conn.SetDeadline(time.Now().Add(5 * time.Minute)) // sending
	for _, m := range msgs {
		for _, to := range m.To {
			if err := c.Mail(es.From); err != nil {
				return fmt.Errorf("MAIL FROM %s: %w", es.From, err)
			}
			if err := c.Rcpt(to); err != nil {
				c.Reset()
				log.Printf("email: recipient %s rejected: %v", to, err)
				continue
			}
			w, err := c.Data()
			if err != nil {
				return err
			}
			w.Write(m.bytes(es.From, es.FromName, to))
			if err := w.Close(); err != nil {
				return fmt.Errorf("sending to %s: %w", to, err)
			}
		}
	}
	return c.Quit()
}

func domainOf(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.IndexAny(u, ":/"); i >= 0 {
		u = u[:i]
	}
	if u == "" || net.ParseIP(u) != nil {
		return "localhost"
	}
	return u
}

func (s *Server) emailSettings() emailSettings {
	var n struct {
		Email       emailSettings `json:"email"`
		MinSeverity string        `json:"min_severity"`
	}
	s.getSetting("notifications", &n)
	return n.Email
}

// ---------- alert emails ----------

type alertMail struct {
	Rule     alertRule
	DeviceID string
	AlertID  int64
	Message  string
	Value    float64
	Resolved bool
}

var (
	mailCooldown   = map[string]time.Time{}
	mailCooldownMu sync.Mutex
)

// alertRecipients: global list (by min severity) + rule addresses + rule user
// groups + users subscribed in their profile - only users allowed to see the device.
func (s *Server) alertRecipients(r alertRule, deviceID string, es emailSettings) []string {
	seen := map[string]bool{}
	var out []string
	add := func(a string) {
		k := strings.ToLower(strings.TrimSpace(a))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, strings.TrimSpace(a))
		}
	}
	var n struct {
		MinSeverity string `json:"min_severity"`
	}
	s.getSetting("notifications", &n)
	if sevRank[r.Severity] >= sevRank[n.MinSeverity] {
		for _, a := range splitAddrs(es.To) {
			add(a)
		}
	}
	for _, a := range splitAddrs(r.Emails) {
		add(a)
	}
	// users: members of the rule's user groups, plus personal subscriptions
	q := `SELECT DISTINCT u.id, u.email, u.alert_email, u.alert_min_severity, COALESCE(m.group_id,0) FROM users u LEFT JOIN user_group_members m ON m.user_id=u.id WHERE u.disabled=0 AND u.email<>''`
	rows, err := s.db.Query(q)
	if err != nil {
		return out
	}
	type urow struct {
		id         int64
		email, sev string
		sub        bool
		groups     map[int64]bool
	}
	users := map[int64]*urow{}
	for rows.Next() {
		var id, gid int64
		var email, sev string
		var sub int
		rows.Scan(&id, &email, &sub, &sev, &gid)
		u := users[id]
		if u == nil {
			u = &urow{id: id, email: email, sev: sev, sub: sub == 1, groups: map[int64]bool{}}
			users[id] = u
		}
		if gid > 0 {
			u.groups[gid] = true
		}
	}
	rows.Close()
	for _, u := range users {
		want := u.sub && sevRank[r.Severity] >= sevRank[u.sev]
		for _, g := range r.EmailGroups {
			if u.groups[g] {
				want = true
			}
		}
		if !want {
			continue
		}
		if p, err := s.loadPrincipal(u.id); err == nil && s.canDevice(p, "alerts.view", deviceID) {
			add(u.email)
		}
	}
	return out
}

func (s *Server) emailAlert(a alertMail) {
	es := s.emailSettings()
	if !es.Enabled || es.Host == "" {
		return
	}
	if a.Resolved && es.NoResolved {
		return
	}
	cd := es.CooldownMin
	if cd <= 0 {
		cd = 15
	}
	key := fmt.Sprintf("%d|%s|%v", a.Rule.ID, a.DeviceID, a.Resolved)
	mailCooldownMu.Lock()
	if t, ok := mailCooldown[key]; ok && time.Since(t) < time.Duration(cd)*time.Minute {
		mailCooldownMu.Unlock()
		return
	}
	mailCooldown[key] = time.Now()
	mailCooldownMu.Unlock()

	to := s.alertRecipients(a.Rule, a.DeviceID, es)
	if len(to) == 0 {
		return
	}
	m := s.buildAlertMail(a)
	m.To = to
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = s.smtpSend(es, []mailMsg{m}); err == nil {
			break
		}
		time.Sleep(time.Duration(30*(attempt+1)) * time.Second)
	}
	if err != nil {
		log.Printf("alert email (%s): %v", a.Rule.Name, err)
		s.audit(nil, nil, "email.failed", a.DeviceID, err.Error())
	}
}

func (s *Server) buildAlertMail(a alertMail) mailMsg {
	var name, hostname, osName, ver, invJ string
	s.db.QueryRow(`SELECT name,hostname,platform,platform_version,inventory FROM devices WHERE id=?`, a.DeviceID).Scan(&name, &hostname, &osName, &ver, &invJ)
	var inv struct {
		IPs []string `json:"ips"`
	}
	json.Unmarshal([]byte(invJ), &inv)
	var ips []string
	for _, ip := range inv.IPs {
		if !strings.Contains(ip, ":") {
			ips = append(ips, ip)
		}
	}
	if name == "" {
		name = a.DeviceID
	}
	sev := strings.ToUpper(a.Rule.Severity)
	colour := map[string]string{"CRITICAL": "#dc2626", "WARNING": "#d97706", "INFO": "#0891b2"}[sev]
	state := sev
	if a.Resolved {
		state, colour = "RESOLVED", "#16a34a"
	}
	subject := fmt.Sprintf("[%s] %s — %s", state, name, a.Rule.Name)
	link := s.cfg.PublicURL + "/#/devices/" + a.DeviceID
	when := time.Now().Format("2006-01-02 15:04:05 MST")
	label, unit := metricLabel(a.Rule.Metric)
	detail := a.Message
	if a.Resolved {
		detail = fmt.Sprintf("%s is back to normal.", a.Rule.Name)
	}
	rows := [][2]string{{"Device", name}, {"Hostname", hostname}, {"OS", strings.TrimSpace(osName + " " + ver)}, {"IP", strings.Join(ips, ", ")}}
	if a.Rule.Metric != "offline" {
		cond := fmt.Sprintf("%s %s %.1f%s", label, a.Rule.Op, a.Rule.Threshold, unit)
		rows = append(rows, [2]string{"Condition", cond})
		if !a.Resolved {
			rows = append(rows, [2]string{"Current value", fmt.Sprintf("%.1f%s", a.Value, unit)})
		}
	}
	rows = append(rows, [2]string{"Time", when})

	var t strings.Builder
	fmt.Fprintf(&t, "%s\n\n%s\n\n", subject, detail)
	for _, r := range rows {
		if r[1] != "" {
			fmt.Fprintf(&t, "%-14s %s\n", r[0]+":", r[1])
		}
	}
	fmt.Fprintf(&t, "\nOpen in PoskillRMM: %s\n", link)

	var hb strings.Builder
	fmt.Fprintf(&hb, `<!doctype html><html><body style="margin:0;padding:24px;background:#f4f6f9;font-family:Segoe UI,Helvetica,Arial,sans-serif;color:#1b2230">
<table role="presentation" width="100%%" style="max-width:560px;margin:auto;background:#fff;border:1px solid #dfe3ea;border-radius:8px;border-collapse:separate;overflow:hidden">
<tr><td style="background:%s;color:#fff;padding:14px 20px;font-weight:600;font-size:15px">%s · %s</td></tr>
<tr><td style="padding:20px"><h2 style="margin:0 0 6px;font-size:18px">%s</h2><p style="margin:0 0 16px;color:#475467">%s</p>
<table role="presentation" style="border-collapse:collapse;font-size:14px">`, colour, html.EscapeString(state), html.EscapeString(a.Rule.Name), html.EscapeString(name), html.EscapeString(detail))
	for _, r := range rows {
		if r[1] != "" {
			fmt.Fprintf(&hb, `<tr><td style="padding:3px 16px 3px 0;color:#667085">%s</td><td style="padding:3px 0">%s</td></tr>`, html.EscapeString(r[0]), html.EscapeString(r[1]))
		}
	}
	fmt.Fprintf(&hb, `</table>
<p style="margin:20px 0 0"><a href="%s" style="background:#2563eb;color:#fff;text-decoration:none;padding:9px 16px;border-radius:6px;display:inline-block">Open device in PoskillRMM</a></p>
</td></tr><tr><td style="padding:12px 20px;border-top:1px solid #dfe3ea;color:#98a2b3;font-size:12px">Sent by PoskillRMM. Change what you receive under Profile → Email alerts.</td></tr></table></body></html>`, html.EscapeString(link))
	return mailMsg{Subject: subject, Text: t.String(), HTML: hb.String()}
}
