package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

// localCert loads (or creates) the self-signed certificate used for LAN / IP
// access and records its SHA-256 fingerprint, which agents pin.
func (s *Server) localCert() (*tls.Certificate, error) {
	certPath := filepath.Join(s.cfg.DataDir, "tls", "server.crt")
	keyPath := filepath.Join(s.cfg.DataDir, "tls", "server.key")
	if _, err := os.Stat(certPath); err != nil {
		if err := s.genSelfSigned(certPath, keyPath); err != nil {
			return nil, err
		}
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(cert.Certificate[0])
	s.certPin = hex.EncodeToString(sum[:])
	return &cert, nil
}

// setupTLS returns the TLS config. In acme / files mode the public name gets
// the trusted certificate and anything else (LAN IP, local hostname) gets the
// self-signed certificate, so the server is reachable both ways.
func (s *Server) setupTLS() (*tls.Config, error) {
	base := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
	if s.cfg.TLSMode == "proxy" {
		return nil, nil
	}
	local, err := s.localCert()
	if err != nil {
		return nil, err
	}
	switch s.cfg.TLSMode {
	case "acme":
		host := s.cfg.PublicHost()
		if host == "" || net.ParseIP(host) != nil {
			return nil, errors.New("RMM_TLS_MODE=acme requires RMM_PUBLIC_URL with a public DNS name")
		}
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(host),
			Cache:      autocert.DirCache(filepath.Join(s.cfg.DataDir, "acme")),
			Email:      s.cfg.ACMEEmail,
		}
		s.acme = m
		c := m.TLSConfig()
		c.MinVersion = tls.VersionTLS12
		inner := c.GetCertificate
		c.GetCertificate = func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if strings.EqualFold(h.ServerName, host) {
				return inner(h)
			}
			return local, nil
		}
		return c, nil
	case "files":
		cert, err := tls.LoadX509KeyPair(s.cfg.TLSCert, s.cfg.TLSKey)
		if err != nil {
			return nil, fmt.Errorf("load TLS cert: %w", err)
		}
		// reload on change (e.g. certbot renewals)
		holder := &certHolder{cert: &cert, certPath: s.cfg.TLSCert, keyPath: s.cfg.TLSKey}
		go holder.watch()
		base.GetCertificate = func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if h.ServerName == "" { // accessed by IP address
				return local, nil
			}
			return holder.get(h)
		}
		return base, nil
	default: // selfsigned
		base.Certificates = []tls.Certificate{*local}
		return base, nil
	}
}

// localURLHosts returns hostnames/IPs from RMM_LOCAL_URLS.
func (c *Config) localURLHosts() []string {
	var out []string
	for _, u := range c.LocalURLs {
		if pu, err := url.Parse(u); err == nil && pu.Hostname() != "" {
			out = append(out, pu.Hostname())
		}
	}
	return out
}

func (s *Server) genSelfSigned(certPath, keyPath string) error {
	os.MkdirAll(filepath.Dir(certPath), 0o700)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	hn, _ := os.Hostname()
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "PoskillRMM", Organization: []string{"PoskillRMM"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	names := append(append([]string{s.cfg.PublicHost(), hn, "localhost"}, s.cfg.ExtraSANs...), s.cfg.localURLHosts()...)
	for _, n := range names {
		if n == "" {
			continue
		}
		if ip := net.ParseIP(n); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else {
			tpl.DNSNames = append(tpl.DNSNames, n)
		}
	}
	tpl.IPAddresses = append(tpl.IPAddresses, net.ParseIP("127.0.0.1"))
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	log.Printf("generated self-signed TLS certificate for %v", names)
	return os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
}

type certHolder struct {
	cert              *tls.Certificate
	certPath, keyPath string
	mod               time.Time
}

func (h *certHolder) get(*tls.ClientHelloInfo) (*tls.Certificate, error) { return h.cert, nil }

func (h *certHolder) watch() {
	for range time.Tick(time.Minute) {
		st, err := os.Stat(h.certPath)
		if err != nil || !st.ModTime().After(h.mod) {
			continue
		}
		if c, err := tls.LoadX509KeyPair(h.certPath, h.keyPath); err == nil {
			h.cert = &c
			h.mod = st.ModTime()
		}
	}
}

func redirectHandler(acme *autocert.Manager, publicURL string) http.Handler {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if publicURL != "" {
			http.Redirect(w, r, publicURL+r.URL.RequestURI(), http.StatusMovedPermanently)
			return
		}
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
	if acme != nil {
		return acme.HTTPHandler(h)
	}
	return h
}
