package server

import (
	"encoding/base32"
	"testing"
)

// RFC 6238 test vectors (SHA-1), truncated to 6 digits.
func TestTOTPVector(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	if got := totpCode(secret, 59); got != "287082" {
		t.Fatalf("totp = %s, want 287082", got)
	}
	if got := totpCode(secret, 1111111109); got != "081804" {
		t.Fatalf("totp = %s, want 081804", got)
	}
}

func TestPrincipalScopes(t *testing.T) {
	p := &Principal{global: map[string]bool{"devices.view": true}, scoped: map[string][]int64{"terminal.use": {5}}}
	if !p.Can("devices.view") || p.Can("terminal.use") {
		t.Fatal("global check wrong")
	}
	if !p.CanAny("terminal.use") || !p.CanGroups("terminal.use", map[int64]bool{5: true}) || p.CanGroups("terminal.use", map[int64]bool{6: true}) {
		t.Fatal("scoped check wrong")
	}
	if !(&Principal{Super: true}).Can("anything") {
		t.Fatal("superadmin must pass")
	}
}

func TestFeatureNormalisation(t *testing.T) {
	f := normFeatures([]string{"terminal", "bogus"})
	if len(f) != 2 || f[0] != "metrics" || f[1] != "terminal" {
		t.Fatalf("normFeatures = %v", f)
	}
	for _, e := range excludedFeatures(f) {
		if e == "metrics" || e == "terminal" {
			t.Fatalf("excluded wrong feature %s", e)
		}
	}
}
