//go:build !no_software

package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Linux VNC: detect the real graphical session (X11 vs Wayland, which
// desktop) and pick a VNC server that can actually capture it.

type gSession struct {
	User, UID, Type, Desktop string
	Env                      map[string]string // DISPLAY, XAUTHORITY, WAYLAND_DISPLAY, XDG_RUNTIME_DIR, DBUS_SESSION_BUS_ADDRESS
}

type vncPlan struct {
	sess   *gSession
	method string // x11vnc | wayvnc | gnome
	err    string
}

func (p vncPlan) describe() string {
	if p.err != "" {
		return p.err
	}
	who := ""
	if p.sess != nil && p.sess.User != "" {
		who = fmt.Sprintf(" for %s's %s session (%s)", p.sess.User, p.sess.Desktop, p.sess.Type)
	}
	switch p.method {
	case "wayvnc":
		return "wayvnc" + who + ", localhost only."
	case "gnome":
		return "GNOME Remote Desktop (VNC)" + who + "."
	}
	return "x11vnc" + who + ", localhost only."
}

// procEnv reads a process environment.
func procEnv(pid string) map[string]string {
	b, err := os.ReadFile("/proc/" + pid + "/environ")
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, kv := range bytes.Split(b, []byte{0}) {
		if k, v, ok := strings.Cut(string(kv), "="); ok {
			m[k] = v
		}
	}
	return m
}

func procUID(pid string) string {
	b, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "Uid:") {
			f := strings.Fields(l)
			if len(f) > 1 {
				return f[1]
			}
		}
	}
	return ""
}

// detectSession finds the active graphical user session.
func detectSession(ctx context.Context) *gSession {
	var cands []*gSession
	if have("loginctl") {
		out, _ := run(ctx, "loginctl", "list-sessions", "--no-legend")
		for _, l := range lines(out) {
			f := strings.Fields(l)
			if len(f) == 0 {
				continue
			}
			info, _ := run(ctx, "loginctl", "show-session", f[0], "-p", "Type", "-p", "Desktop", "-p", "Active", "-p", "Name", "-p", "User", "-p", "Class", "-p", "Remote")
			kv := map[string]string{}
			for _, il := range lines(info) {
				if k, v, ok := strings.Cut(il, "="); ok {
					kv[k] = v
				}
			}
			if (kv["Type"] != "x11" && kv["Type"] != "wayland") || kv["Remote"] == "yes" {
				continue
			}
			s := &gSession{User: kv["Name"], UID: kv["User"], Type: kv["Type"], Desktop: kv["Desktop"]}
			if kv["Active"] == "yes" {
				cands = append([]*gSession{s}, cands...)
			} else {
				cands = append(cands, s)
			}
		}
	}
	// Pick up the session's environment from one of the user's processes.
	pids, _ := filepath.Glob("/proc/[0-9]*")
	findEnv := func(uid string) map[string]string {
		var best map[string]string
		for _, p := range pids {
			pid := filepath.Base(p)
			if uid != "" && procUID(pid) != uid {
				continue
			}
			env := procEnv(pid)
			if env["WAYLAND_DISPLAY"] != "" || env["DISPLAY"] != "" {
				if best == nil || (env["WAYLAND_DISPLAY"] != "" && best["WAYLAND_DISPLAY"] == "") || (env["XAUTHORITY"] != "" && best["XAUTHORITY"] == "") {
					best = env
				}
			}
		}
		return best
	}
	for _, s := range cands {
		if env := findEnv(s.UID); env != nil {
			s.Env = env
			if s.Desktop == "" {
				s.Desktop = env["XDG_CURRENT_DESKTOP"]
			}
			if s.Type == "wayland" && env["WAYLAND_DISPLAY"] == "" {
				continue
			}
			return s
		}
	}
	// No loginctl info: guess from any process with a display.
	for _, p := range pids {
		pid := filepath.Base(p)
		uid := procUID(pid)
		if uid == "0" {
			continue
		}
		env := procEnv(pid)
		if env["WAYLAND_DISPLAY"] != "" || env["DISPLAY"] != "" {
			s := &gSession{UID: uid, Type: "x11", Desktop: env["XDG_CURRENT_DESKTOP"], Env: env}
			if env["WAYLAND_DISPLAY"] != "" {
				s.Type = "wayland"
			}
			if u, err := user.LookupId(uid); err == nil {
				s.User = u.Username
			}
			return s
		}
	}
	return nil
}

func planLinuxVNC(ctx context.Context) vncPlan {
	s := detectSession(ctx)
	if s == nil {
		if linuxHasDesktop() {
			// X server without a logged-in user (login screen on X11)
			return vncPlan{method: "x11vnc", sess: &gSession{Type: "x11", Desktop: "login screen", Env: map[string]string{"DISPLAY": ":0"}}}
		}
		return vncPlan{err: "No graphical session found (headless server, or nobody logged in on a Wayland desktop) — use the terminal instead."}
	}
	return planFor(s)
}

// planFor chooses the VNC method for a detected session.
func planFor(s *gSession) vncPlan {
	if s.Type == "x11" {
		return vncPlan{sess: s, method: "x11vnc"}
	}
	d := strings.ToLower(s.Desktop)
	switch {
	case strings.Contains(d, "gnome") || strings.Contains(d, "ubuntu") || strings.Contains(d, "pop"):
		return vncPlan{sess: s, method: "gnome"}
	case strings.Contains(d, "kde") || strings.Contains(d, "plasma"):
		return vncPlan{sess: s, err: "KDE Plasma on Wayland has no unattended VNC server. Either pick \"Plasma (X11)\" on the login screen (then VNC works), or use KDE's Remote Desktop (System Settings → Remote Desktop, RDP) and connect with the RDP tunnel under Remote access."}
	}
	for _, w := range []string{"sway", "hyprland", "river", "labwc", "wayfire", "dwl", "qtile", "hikari", "cage"} {
		if strings.Contains(d, w) {
			return vncPlan{sess: s, method: "wayvnc"}
		}
	}
	return vncPlan{sess: s, err: fmt.Sprintf("Wayland desktop %q isn't supported for unattended VNC (works with X11 sessions, GNOME, and wlroots compositors like Sway/Hyprland).", s.Desktop)}
}

func linuxHasDesktop() bool {
	m, _ := filepath.Glob("/tmp/.X11-unix/X*")
	return len(m) > 0
}

const vncUnitPath = "/etc/systemd/system/poskill-vnc.service"

func writeVNCUnit(ctx context.Context, desc, userName string, env map[string]string, execStart string) error {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=" + desc + "\nAfter=graphical.target\n\n[Service]\n")
	if userName != "" {
		b.WriteString("User=" + userName + "\n")
	}
	for k, v := range env {
		if v != "" {
			b.WriteString(fmt.Sprintf("Environment=%s=%s\n", k, v))
		}
	}
	b.WriteString("ExecStart=" + execStart + "\nRestart=always\nRestartSec=5\n\n[Install]\nWantedBy=graphical.target\n")
	if err := os.WriteFile(vncUnitPath, []byte(b.String()), 0o644); err != nil {
		return err
	}
	run(ctx, "systemctl", "daemon-reload")
	run(ctx, "systemctl", "enable", "poskill-vnc")
	_, err := run(ctx, "systemctl", "restart", "poskill-vnc")
	return err
}

func waitVNC(ctx context.Context, logHint string) error {
	for i := 0; i < 10; i++ {
		time.Sleep(time.Second)
		if portOpen(5900) {
			return nil
		}
	}
	st, _ := run(ctx, "journalctl", "-u", "poskill-vnc", "-n", "15", "--no-pager")
	return fmt.Errorf("VNC server did not start. %s\n%s", logHint, st)
}

func installVNCLinux(ctx context.Context, pass string) (string, error) {
	plan := planLinuxVNC(ctx)
	if plan.err != "" {
		return "", errors.New(plan.err)
	}
	if !have("systemctl") {
		return "", errors.New("systemd is required to run the VNC server as a service")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Detected: %s\n", plan.describe())
	s := plan.sess
	run(ctx, "systemctl", "stop", "poskill-vnc")
	switch plan.method {
	case "x11vnc":
		need := []string{}
		if !have("x11vnc") {
			need = append(need, "x11vnc")
		}
		if len(need) > 0 {
			o, err := installPkgs(ctx, need...)
			b.WriteString(o)
			if err != nil {
				return b.String(), fmt.Errorf("installing x11vnc failed (on RHEL/Rocky/Alma enable EPEL first): %w", err)
			}
		}
		os.MkdirAll(ConfigDir(), 0o700)
		passFile := filepath.Join(ConfigDir(), "vnc.pass")
		if o, err := run(ctx, "x11vnc", "-storepasswd", pass, passFile); err != nil {
			return b.String() + o, err
		}
		display, auth := s.Env["DISPLAY"], s.Env["XAUTHORITY"]
		if display == "" {
			display = ":0"
		}
		if auth == "" {
			auth = "guess"
			if s.UID != "" {
				if u, err := user.LookupId(s.UID); err == nil {
					if _, err := os.Stat(filepath.Join(u.HomeDir, ".Xauthority")); err == nil {
						auth = filepath.Join(u.HomeDir, ".Xauthority")
					}
				}
			}
		}
		exec := fmt.Sprintf("/usr/bin/x11vnc -display %s -auth %s -forever -shared -localhost -rfbport 5900 -rfbauth %s -noxdamage -o /var/log/poskill-vnc.log", display, auth, passFile)
		if err := writeVNCUnit(ctx, "PoskillRMM VNC (x11vnc, localhost only)", "", nil, exec); err != nil {
			return b.String(), err
		}
		if err := waitVNC(ctx, "See /var/log/poskill-vnc.log."); err != nil {
			return b.String(), err
		}
	case "wayvnc":
		if !have("wayvnc") {
			o, err := installPkgs(ctx, "wayvnc")
			b.WriteString(o)
			if err != nil {
				return b.String(), fmt.Errorf("installing wayvnc failed: %w", err)
			}
		}
		rt := s.Env["XDG_RUNTIME_DIR"]
		if rt == "" && s.UID != "" {
			rt = "/run/user/" + s.UID
		}
		// No VNC password: wayvnc only supports password auth over TLS/RSA-AES;
		// it listens on 127.0.0.1 so it's only reachable through the authenticated agent tunnel.
		env := map[string]string{"XDG_RUNTIME_DIR": rt, "WAYLAND_DISPLAY": s.Env["WAYLAND_DISPLAY"]}
		if err := writeVNCUnit(ctx, "PoskillRMM VNC (wayvnc, localhost only)", s.User, env, "/usr/bin/wayvnc 127.0.0.1 5900"); err != nil {
			return b.String(), err
		}
		if err := waitVNC(ctx, "wayvnc needs a running wlroots session for that user."); err != nil {
			return b.String(), err
		}
		b.WriteString("\nNote: wayvnc runs without a VNC password; it only listens on localhost (reachable only through the agent tunnel). Leave the password field empty.\n")
	case "gnome":
		if !have("grdctl") {
			o, err := installPkgs(ctx, "gnome-remote-desktop")
			b.WriteString(o)
			if err != nil {
				return b.String(), fmt.Errorf("installing gnome-remote-desktop failed: %w", err)
			}
		}
		rt := s.Env["XDG_RUNTIME_DIR"]
		if rt == "" {
			rt = "/run/user/" + s.UID
		}
		bus := s.Env["DBUS_SESSION_BUS_ADDRESS"]
		if bus == "" {
			bus = "unix:path=" + rt + "/bus"
		}
		asUser := func(args ...string) (string, error) {
			full := append([]string{"-u", s.User, "--", "env", "XDG_RUNTIME_DIR=" + rt, "DBUS_SESSION_BUS_ADDRESS=" + bus}, args...)
			return run(ctx, "runuser", full...)
		}
		for _, args := range [][]string{
			{"grdctl", "vnc", "enable"},
			{"grdctl", "vnc", "set-auth-method", "password"},
			{"grdctl", "vnc", "set-password", pass},
			{"grdctl", "vnc", "disable-view-only"},
			{"systemctl", "--user", "enable", "--now", "gnome-remote-desktop.service"},
			{"systemctl", "--user", "restart", "gnome-remote-desktop.service"},
		} {
			o, err := asUser(args...)
			b.WriteString(o)
			if err != nil {
				return b.String(), fmt.Errorf("%s: %w (the user's keyring must be unlocked)", strings.Join(args[:2], " "), err)
			}
		}
		for i := 0; i < 10 && !portOpen(5900); i++ {
			time.Sleep(time.Second)
		}
		if !portOpen(5900) {
			return b.String(), errors.New("GNOME Remote Desktop did not start listening on port 5900")
		}
		b.WriteString("\nNote: GNOME Remote Desktop listens on all interfaces (port 5900), protected by the VNC password.\n")
	}
	b.WriteString("\nVNC server running on 127.0.0.1:5900")
	return b.String(), nil
}

var _ = strconv.Itoa
