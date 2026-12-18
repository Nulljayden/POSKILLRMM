package server

import (
	"net"
	"net/http"
	"testing"
)

func TestCoversPerm(t *testing.T) {
	p := &Principal{global: map[string]bool{"devices.view": true}, scoped: map[string][]int64{"terminal.use": {5, 6}}}
	if !p.coversPerm("devices.view", true, nil) {
		t.Fatal("global perm should cover an all-devices grant")
	}
	if p.coversPerm("users.manage", true, nil) {
		t.Fatal("missing perm must not be covered")
	}
	if !p.coversPerm("terminal.use", false, []int64{5}) || p.coversPerm("terminal.use", false, []int64{5, 7}) {
		t.Fatal("scoped coverage wrong")
	}
	if p.coversPerm("terminal.use", true, nil) {
		t.Fatal("scoped perm must not cover an all-devices grant")
	}
}

func TestTrustedProxy(t *testing.T) {
	_, lan, _ := net.ParseCIDR("172.16.0.0/12")
	s := &Server{cfg: &Config{TrustProxy: true, TrustedProxies: []*net.IPNet{lan}}}
	r := &http.Request{RemoteAddr: "203.0.113.9:5555", Header: http.Header{"Cf-Connecting-Ip": {"1.2.3.4"}}}
	if got := s.clientIP(r); got != "203.0.113.9" {
		t.Fatalf("untrusted peer's header was believed: %s", got)
	}
	r.RemoteAddr = "172.18.0.4:5555"
	if got := s.clientIP(r); got != "1.2.3.4" {
		t.Fatalf("trusted proxy header ignored: %s", got)
	}
}
