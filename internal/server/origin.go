package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// requestOrigin returns the https:// origin the current client is using
// (LAN IP, local hostname or public name), so nothing bounces a LAN session
// over to the public address.
func (s *Server) requestOrigin(r *http.Request) string {
	host := r.Host
	if s.cfg.TrustProxy && r.Header.Get("X-Forwarded-Host") != "" && s.fromTrustedProxy(r) {
		host = strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	}
	if host == "" {
		return s.cfg.PublicURL
	}
	return "https://" + host
}

// allURLs is the public URL followed by the configured LAN URLs.
func (s *Server) allURLs() []string {
	out := []string{s.cfg.PublicURL}
	for _, u := range s.cfg.LocalURLs {
		if u != s.cfg.PublicURL {
			out = append(out, u)
		}
	}
	return out
}

// fallbacksFor returns every known address except primary (agents fail over to these).
func (s *Server) fallbacksFor(primary string) string {
	var out []string
	for _, u := range s.allURLs() {
		if !strings.EqualFold(u, primary) {
			out = append(out, u)
		}
	}
	return strings.Join(out, ",")
}

// httpsTargetFor maps a plain-HTTP request to the HTTPS address on the SAME host.
// The HTTPS port comes from a configured URL with that hostname, else the public URL's port.
func (s *Server) httpsTargetFor(r *http.Request) string {
	host := stripPort(r.Host)
	for _, u := range s.allURLs() {
		if pu, err := url.Parse(u); err == nil && strings.EqualFold(pu.Hostname(), host) {
			return u
		}
	}
	port := ""
	if pu, err := url.Parse(s.cfg.PublicURL); err == nil && pu.Port() != "" {
		port = pu.Port()
	}
	if port != "" {
		return "https://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "https://" + host
}
