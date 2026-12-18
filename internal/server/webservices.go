package server

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// Web pages: services reachable from a device (usually 127.0.0.1 on a
// container / VM host) that users can open from anywhere:
//   - locally at http(s)://127.0.0.1:<local_port> with the connector
//     (`poskill-agent connect`), or
//   - in the browser through the web-page proxy origin, which is a separate
//     origin from the RMM UI so proxied apps can't reach RMM sessions.

type webService struct {
	ID        int64  `json:"id"`
	DeviceID  string `json:"device_id"`
	Device    string `json:"device_name"`
	Online    bool   `json:"online"`
	Name      string `json:"name"`
	Scheme    string `json:"scheme"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Path      string `json:"path"`
	LocalPort int    `json:"local_port"`
	CreatedBy string `json:"created_by"`
}

const webCols = `w.id,w.device_id,COALESCE(d.name,''),w.name,w.scheme,w.host,w.port,w.path,w.local_port,w.created_by`

func (s *Server) scanWeb(sc interface{ Scan(...any) error }) (*webService, error) {
	w := &webService{}
	if err := sc.Scan(&w.ID, &w.DeviceID, &w.Device, &w.Name, &w.Scheme, &w.Host, &w.Port, &w.Path, &w.LocalPort, &w.CreatedBy); err != nil {
		return nil, err
	}
	w.Online = s.hub.Online(w.DeviceID)
	return w, nil
}

func (s *Server) listWeb(p *Principal, deviceID string) ([]*webService, error) {
	q := `SELECT ` + webCols + ` FROM web_services w LEFT JOIN devices d ON d.id=w.device_id`
	args := []any{}
	if deviceID != "" {
		q += ` WHERE w.device_id=?`
		args = append(args, deviceID)
	}
	rows, err := s.db.Query(q+` ORDER BY d.name, w.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*webService{}
	for rows.Next() {
		w, err := s.scanWeb(rows)
		if err != nil {
			return nil, err
		}
		if s.canDevice(p, "tunnel.use", w.DeviceID) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (s *Server) getWeb(id string) (*webService, error) {
	return s.scanWeb(s.db.QueryRow(`SELECT `+webCols+` FROM web_services w LEFT JOIN devices d ON d.id=w.device_id WHERE w.id=?`, id))
}

func (s *Server) handleListWeb(w http.ResponseWriter, r *http.Request, p *Principal) error {
	ws, err := s.listWeb(p, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, map[string]any{"services": ws, "proxy": s.cfg.WebURLs != nil, "proxy_urls": s.cfg.WebURLs})
	return nil
}

var webHostRe = regexp.MustCompile(`^[A-Za-z0-9.\-:\[\]]+$`)

func (s *Server) handleSaveWeb(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req webService
	if err := readJSON(r, &req); err != nil {
		return err
	}
	var existing *webService
	if wid := r.PathValue("wid"); wid != "" {
		e, err := s.getWeb(wid)
		if err != nil {
			return err
		}
		existing, req.DeviceID = e, e.DeviceID
	} else {
		req.DeviceID = r.PathValue("id")
	}
	if !s.canDevice(p, "devices.edit", req.DeviceID) || !s.canDevice(p, "tunnel.use", req.DeviceID) {
		return errForbidden
	}
	req.Scheme = strings.ToLower(req.Scheme)
	if req.Scheme != "https" {
		req.Scheme = "http"
	}
	if req.Host == "" {
		req.Host = "127.0.0.1"
	}
	if !webHostRe.MatchString(req.Host) || req.Port <= 0 || req.Port > 65535 || strings.TrimSpace(req.Name) == "" {
		return errStatus(400, "name, host and a valid port are required")
	}
	if !strings.HasPrefix(req.Path, "/") {
		req.Path = "/" + req.Path
	}
	if existing != nil {
		lp := existing.LocalPort
		if req.LocalPort > 0 {
			lp = req.LocalPort
		}
		if _, err := s.db.Exec(`UPDATE web_services SET name=?,scheme=?,host=?,port=?,path=?,local_port=? WHERE id=?`, req.Name, req.Scheme, req.Host, req.Port, req.Path, lp, existing.ID); err != nil {
			return errStatus(409, "local port %d is already used by another web page", lp)
		}
	} else {
		lp := req.LocalPort
		if lp <= 0 {
			// Prefer the service's own port (absolute redirects then keep working
			// through the connector); ports < 1024 need admin rights locally, so
			// use port + 10000 for those. Then the next free one.
			lp = req.Port
			if lp < 1024 {
				lp = 10000 + req.Port
			}
			for i := 0; i < 2000; i++ {
				var n int
				s.db.QueryRow(`SELECT COUNT(*) FROM web_services WHERE local_port=?`, lp).Scan(&n)
				if n == 0 {
					break
				}
				lp++
			}
		}
		if _, err := s.db.Exec(`INSERT INTO web_services(device_id,name,scheme,host,port,path,local_port,created_by,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			req.DeviceID, req.Name, req.Scheme, req.Host, req.Port, req.Path, lp, p.Username, now()); err != nil {
			return errStatus(409, "local port %d is already used by another web page", lp)
		}
	}
	s.audit(r, p, "web.save", req.DeviceID, req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteWeb(w http.ResponseWriter, r *http.Request, p *Principal) error {
	e, err := s.getWeb(r.PathValue("wid"))
	if err != nil {
		return err
	}
	if !s.canDevice(p, "devices.edit", e.DeviceID) {
		return errForbidden
	}
	s.db.Exec(`DELETE FROM web_services WHERE id=?`, e.ID)
	s.audit(r, p, "web.delete", e.DeviceID, e.Name)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- in-browser proxy origin ----------

type webSess struct {
	userID int64
	webID  int64
	exp    time.Time
}

var (
	webOpenTokens sync.Map // one-time token -> webSess
	webSessions   sync.Map // cookie -> webSess
)

const webCookie = "rmm_web"

// webURLFor picks the proxy-origin address matching the host the user is on.
func (s *Server) webURLFor(r *http.Request) string {
	if len(s.cfg.WebURLs) == 0 {
		return ""
	}
	host := stripPort(strings.TrimPrefix(s.requestOrigin(r), "https://"))
	for _, u := range s.cfg.WebURLs {
		if pu, err := url.Parse(u); err == nil && strings.EqualFold(pu.Hostname(), host) {
			return u
		}
	}
	return s.cfg.WebURLs[0]
}

func (s *Server) handleOpenWeb(w http.ResponseWriter, r *http.Request, p *Principal) error {
	e, err := s.getWeb(r.PathValue("wid"))
	if err != nil {
		return err
	}
	if !s.canDevice(p, "tunnel.use", e.DeviceID) {
		return errForbidden
	}
	base := s.webURLFor(r)
	if base == "" {
		return errStatus(400, "the in-browser web proxy is not configured (RMM_WEB_URLS) — use the local connector instead")
	}
	tok := randToken(24)
	webOpenTokens.Store(tok, webSess{userID: p.UserID, webID: e.ID, exp: time.Now().Add(time.Minute)})
	s.audit(r, p, "web.open", e.DeviceID, e.Name)
	writeJSON(w, map[string]string{"url": base + "/__rmm_open?t=" + tok})
	return nil
}

// webHostDispatch routes requests for a web-proxy hostname (e.g. a second
// Cloudflare Tunnel hostname pointing at the same port) to the proxy.
func (s *Server) webHostDispatch(next http.Handler) http.Handler {
	hosts := map[string]bool{}
	for _, u := range s.cfg.WebURLs {
		if pu, err := url.Parse(u); err == nil {
			hosts[strings.ToLower(pu.Host)] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := strings.ToLower(r.Host)
		if s.cfg.TrustProxy && r.Header.Get("X-Forwarded-Host") != "" && s.fromTrustedProxy(r) {
			h = strings.ToLower(r.Header.Get("X-Forwarded-Host"))
		}
		if len(hosts) > 0 && hosts[h] {
			s.handleWebProxy(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func webErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><title>PoskillRMM web proxy</title><body style="font:15px system-ui;padding:40px;background:#0f1218;color:#e6e9ef"><h2>PoskillRMM web proxy</h2><p>%s</p><p style="color:#8b94a7">Open web pages from a device's <b>Web pages</b> tab in PoskillRMM.</p>`, msg)
}

func (s *Server) handleWebProxy(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/__rmm_open" {
		v, ok := webOpenTokens.LoadAndDelete(r.URL.Query().Get("t"))
		if !ok || time.Now().After(v.(webSess).exp) {
			webErr(w, 403, "This link has expired. Click <b>Open</b> again in PoskillRMM.")
			return
		}
		ws := v.(webSess)
		ws.exp = time.Now().Add(time.Duration(s.sessionHours()) * time.Hour)
		cookie := randToken(32)
		webSessions.Store(cookie, ws)
		http.SetCookie(w, &http.Cookie{Name: webCookie, Value: cookie, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		e, err := s.getWeb(strconv.FormatInt(ws.webID, 10))
		target := "/"
		if err == nil {
			target = e.Path
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	c, err := r.Cookie(webCookie)
	if err != nil {
		webErr(w, 401, "Not signed in to a web page.")
		return
	}
	v, ok := webSessions.Load(c.Value)
	if !ok || time.Now().After(v.(webSess).exp) {
		webErr(w, 401, "Your web-page session expired. Click <b>Open</b> again in PoskillRMM.")
		return
	}
	ws := v.(webSess)
	p, err := s.loadPrincipal(ws.userID)
	if err != nil {
		webErr(w, 403, "Account disabled.")
		return
	}
	e, err := s.getWeb(strconv.FormatInt(ws.webID, 10))
	if err != nil || !s.canDevice(p, "tunnel.use", e.DeviceID) {
		webErr(w, 403, "You no longer have access to this web page.")
		return
	}
	if !s.hub.Online(e.DeviceID) {
		webErr(w, 503, "The device "+e.Device+" is offline.")
		return
	}
	s.webProxyFor(e).ServeHTTP(w, r)
}

var (
	webProxies   sync.Map // key -> *httputil.ReverseProxy
	webProxiesMu sync.Mutex
)

// webProxyFor returns a reverse proxy that dials the service through the agent.
func (s *Server) webProxyFor(e *webService) *httputil.ReverseProxy {
	key := fmt.Sprintf("%s|%s|%s|%d", e.DeviceID, e.Scheme, e.Host, e.Port)
	if v, ok := webProxies.Load(key); ok {
		return v.(*httputil.ReverseProxy)
	}
	webProxiesMu.Lock()
	defer webProxiesMu.Unlock()
	target := &url.URL{Scheme: e.Scheme, Host: net.JoinHostPort(e.Host, strconv.Itoa(e.Port))}
	dev, host, port := e.DeviceID, e.Host, e.Port
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			fc, err := s.hub.OpenStream(ctx, dev, "tunnel", map[string]any{"host": host, "port": port})
			if err != nil {
				return nil, err
			}
			return proto.NewNetConn(fc), nil
		},
		// services on devices nearly always use self-signed certificates
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		ForceAttemptHTTP2:     false,
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host // many apps check Host
			// Never forward PoskillRMM cookies to the service. Browsers don't
			// isolate cookies by port, so on a same-IP / other-port setup the RMM
			// session cookie would otherwise reach the device's app.
			var keep []string
			for _, c := range pr.Out.Cookies() {
				if c.Name != webCookie && c.Name != sessionCookie {
					keep = append(keep, c.Name+"="+c.Value)
				}
			}
			pr.Out.Header.Del("Cookie")
			if len(keep) > 0 {
				pr.Out.Header.Set("Cookie", strings.Join(keep, "; "))
			}
			pr.Out.Header.Del("X-Forwarded-For")
			// rewrite Origin/Referer so CSRF checks in the app see "itself"
			if o := pr.In.Header.Get("Origin"); o != "" {
				pr.Out.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
			if ref := pr.In.Header.Get("Referer"); ref != "" {
				if u, err := url.Parse(ref); err == nil {
					u.Scheme, u.Host = target.Scheme, target.Host
					pr.Out.Header.Set("Referer", u.String())
				}
			}
		},
		Transport: tr,
		ModifyResponse: func(resp *http.Response) error {
			// absolute redirects to the service's own address -> relative
			if loc := resp.Header.Get("Location"); loc != "" {
				if u, err := url.Parse(loc); err == nil && u.Host != "" && (strings.EqualFold(u.Host, target.Host) || strings.EqualFold(u.Hostname(), host) || u.Hostname() == "localhost") {
					u.Scheme, u.Host = "", ""
					resp.Header.Set("Location", u.String())
				}
			}
			// cookies: drop Domain (it would not match the proxy host); keep Secure since we're HTTPS
			if sc := resp.Header.Values("Set-Cookie"); len(sc) > 0 {
				resp.Header.Del("Set-Cookie")
				dom := regexp.MustCompile(`(?i);\s*domain=[^;]*`)
				for _, c := range sc {
					name := strings.TrimSpace(strings.SplitN(c, "=", 2)[0])
					if name == sessionCookie || name == webCookie {
						continue // the app must not overwrite PoskillRMM cookies
					}
					resp.Header.Add("Set-Cookie", dom.ReplaceAllString(c, ""))
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("web proxy %s: %v", target, err)
			webErr(w, 502, "Could not reach "+target.String()+" from the device: "+template(err.Error()))
		},
	}
	webProxies.Store(key, rp)
	return rp
}

func template(s string) string {
	return strings.NewReplacer("<", "&lt;", ">", "&gt;", "&", "&amp;").Replace(s)
}

// handleConnectorDownload serves a small agent binary for use as the local
// connector (`poskill-agent connect`), available to any signed-in user.
func (s *Server) handleConnectorDownload(w http.ResponseWriter, r *http.Request, p *Principal) error {
	q := r.URL.Query()
	sp := BuildSpec{OS: q.Get("os"), Arch: q.Get("arch"), Features: []string{"metrics"}, Server: s.requestOrigin(r), Pin: s.certPin, Fallback: s.fallbacksFor(s.requestOrigin(r))}
	s.audit(r, p, "connector.download", sp.OS+"/"+sp.Arch, nil)
	return s.serveBuild(w, r, sp)
}

var _ = sql.ErrNoRows
