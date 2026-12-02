//go:build !no_software

package agent

import "testing"

func TestPlanFor(t *testing.T) {
	cases := []struct {
		typ, desktop, method string
		ok                   bool
	}{
		{"x11", "KDE", "x11vnc", true},
		{"x11", "XFCE", "x11vnc", true},
		{"wayland", "KDE", "", false},
		{"wayland", "GNOME", "gnome", true},
		{"wayland", "ubuntu:GNOME", "gnome", true},
		{"wayland", "Hyprland", "wayvnc", true},
		{"wayland", "sway", "wayvnc", true},
		{"wayland", "COSMIC", "", false},
	}
	for _, c := range cases {
		p := planFor(&gSession{Type: c.typ, Desktop: c.desktop})
		if (p.err == "") != c.ok || (c.ok && p.method != c.method) {
			t.Errorf("%s/%s: got method=%q err=%q", c.typ, c.desktop, p.method, p.err)
		}
	}
}
