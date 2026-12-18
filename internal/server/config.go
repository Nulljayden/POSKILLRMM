package server

import (
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config is read from environment variables (Docker friendly).
type Config struct {
	DataDir      string // RMM_DATA_DIR
	Listen       string // RMM_LISTEN (default :443)
	HTTPRedirect string // RMM_HTTP_REDIRECT (default :80, "" to disable)
	PublicURL    string // RMM_PUBLIC_URL e.g. https://rmm.example.com
	TLSMode      string // RMM_TLS_MODE: selfsigned | acme | files | proxy
	TLSCert      string // RMM_TLS_CERT
	TLSKey       string // RMM_TLS_KEY
	ACMEEmail    string // RMM_ACME_EMAIL
	ExtraSANs    []string
	WebListen    string   // RMM_WEB_LISTEN: extra HTTPS listener for the web-page proxy origin (e.g. :8444)
	WebURLs      []string // RMM_WEB_URLS: addresses of the web-page proxy origin (separate from the RMM UI)
	LocalURLs    []string // RMM_LOCAL_URLS: extra addresses (e.g. https://192.168.1.10:30725) agents fall back to
	AdminUser    string   // RMM_ADMIN_USER
	AdminPass    string   // RMM_ADMIN_PASSWORD
	AgentSrc     string   // RMM_AGENT_SRC (source tree used to build custom agents)
	Prebuilt     string   // RMM_AGENT_PREBUILT (dir of prebuilt agent binaries)
	TrustProxy   bool     // RMM_TRUST_PROXY: honour X-Forwarded-For / -Proto
	// RMM_TRUSTED_PROXIES: IPs / CIDRs of your reverse proxy or cloudflared (e.g. 172.16.5.2,10.0.10.0/24).
	// Forwarded-IP headers are only believed from these; unset = loopback and private addresses.
	TrustedProxies []*net.IPNet
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func LoadConfig() *Config {
	c := &Config{
		DataDir:      env("RMM_DATA_DIR", "./data"),
		Listen:       env("RMM_LISTEN", ":443"),
		HTTPRedirect: os.Getenv("RMM_HTTP_REDIRECT"),
		PublicURL:    strings.TrimRight(env("RMM_PUBLIC_URL", ""), "/"),
		TLSMode:      env("RMM_TLS_MODE", "selfsigned"),
		TLSCert:      env("RMM_TLS_CERT", ""),
		TLSKey:       env("RMM_TLS_KEY", ""),
		ACMEEmail:    env("RMM_ACME_EMAIL", ""),
		AdminUser:    env("RMM_ADMIN_USER", "admin"),
		AdminPass:    env("RMM_ADMIN_PASSWORD", ""),
		AgentSrc:     env("RMM_AGENT_SRC", "."),
		Prebuilt:     env("RMM_AGENT_PREBUILT", "./agents"),
	}
	if _, set := os.LookupEnv("RMM_HTTP_REDIRECT"); !set {
		c.HTTPRedirect = ":80"
	}
	c.TrustProxy, _ = strconv.ParseBool(env("RMM_TRUST_PROXY", "false"))
	tp := env("RMM_TRUSTED_PROXIES", "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7")
	for _, part := range strings.Split(tp, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			if strings.Contains(part, ":") {
				part += "/128"
			} else {
				part += "/32"
			}
		}
		if _, n, err := net.ParseCIDR(part); err == nil {
			c.TrustedProxies = append(c.TrustedProxies, n)
		}
	}
	if c.TLSMode == "proxy" {
		c.TrustProxy = true
		if os.Getenv("RMM_LISTEN") == "" {
			c.Listen = ":8080"
		}
		c.HTTPRedirect = ""
	}
	c.WebListen = env("RMM_WEB_LISTEN", "")
	for _, u := range strings.Split(env("RMM_WEB_URLS", ""), ",") {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			c.WebURLs = append(c.WebURLs, u)
		}
	}
	for _, u := range strings.Split(env("RMM_LOCAL_URLS", ""), ",") {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			c.LocalURLs = append(c.LocalURLs, u)
		}
	}
	for _, s := range strings.Split(env("RMM_TLS_SANS", ""), ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.ExtraSANs = append(c.ExtraSANs, s)
		}
	}
	return c
}

// PublicHost returns the host part of the public URL.
func (c *Config) PublicHost() string {
	u, err := url.Parse(c.PublicURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
