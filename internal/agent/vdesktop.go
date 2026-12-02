//go:build !no_software

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Virtual desktop: a separate, hidden X11 desktop session (TigerVNC Xvnc +
// the user's desktop environment) that runs alongside whatever is on the
// physical screen - e.g. next to a KDE Plasma Wayland session. It never
// touches the physical session.

const (
	vdeskUnit   = "/etc/systemd/system/poskill-vdesktop.service"
	vdeskScript = "/var/lib/poskillrmm/vdesktop.sh"
)

type vdeskState struct {
	User    string `json:"user"`
	Display int    `json:"display"`
	Port    int    `json:"port"`
	Session string `json:"session"`
}

func vdeskStatePath() string { return filepath.Join(ConfigDir(), "vdesktop.json") }

func loadVdesk() *vdeskState {
	b, err := os.ReadFile(vdeskStatePath())
	if err != nil {
		return nil
	}
	var s vdeskState
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	return &s
}

// desktop session commands that work on an X11 server, in preference order.
var x11Sessions = []struct{ bin, name, pkgHint string }{
	{"startplasma-x11", "KDE Plasma (X11)", "plasma-x11-session"},
	{"startxfce4", "Xfce", "xfce4"},
	{"cinnamon-session", "Cinnamon", ""},
	{"mate-session", "MATE", ""},
	{"startlxqt", "LXQt", ""},
	{"startlxde", "LXDE", ""},
	{"openbox-session", "Openbox", ""},
	{"i3", "i3", ""},
}

func xvncBin() string {
	for _, b := range []string{"Xvnc", "Xtigervnc"} {
		if p, err := exec.LookPath(b); err == nil {
			return p
		}
	}
	return ""
}

func vncPasswdBin() string {
	for _, b := range []string{"vncpasswd", "tigervncpasswd"} {
		if p, err := exec.LookPath(b); err == nil {
			return p
		}
	}
	return ""
}

// desktopUser picks the user whose desktop to start: the logged-in graphical
// user, else the first regular account (UID >= 1000).
func desktopUser(ctx context.Context) (*user.User, error) {
	if s := detectSession(ctx); s != nil && s.UID != "" && s.UID != "0" {
		if u, err := user.LookupId(s.UID); err == nil {
			return u, nil
		}
	}
	b, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return nil, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 7 {
			continue
		}
		uid, _ := strconv.Atoi(f[2])
		if uid >= 1000 && uid < 60000 && !strings.HasSuffix(f[6], "nologin") && !strings.HasSuffix(f[6], "false") {
			return user.LookupId(f[2])
		}
	}
	return nil, errors.New("no regular user account found to run the desktop as")
}

func vdeskSupport() (bool, string) {
	if runtime.GOOS != "linux" {
		return false, "Linux only."
	}
	if !have("systemctl") {
		return false, "Needs systemd."
	}
	for _, s := range x11Sessions {
		if have(s.bin) {
			return true, "Starts a separate, hidden " + s.name + " desktop in TigerVNC. Your physical screen and its session are not touched; open windows there are not visible here."
		}
	}
	if have("plasmashell") || have("startplasma-wayland") {
		return true, "Will install the Plasma X11 session and start a separate, hidden KDE desktop in TigerVNC (physical screen untouched)."
	}
	return false, "No X11-capable desktop installed (install e.g. xfce4 or the Plasma X11 session)."
}

func installVdesktop(ctx context.Context, pass string) (map[string]any, string, error) {
	ok, note := vdeskSupport()
	if !ok {
		return nil, "", errors.New(note)
	}
	var b strings.Builder
	// TigerVNC
	if xvncBin() == "" || vncPasswdBin() == "" {
		m, err := getManager("")
		if err != nil {
			return nil, "", err
		}
		pkg := map[string]string{"apt": "tigervnc-standalone-server tigervnc-tools", "dnf": "tigervnc-server", "yum": "tigervnc-server", "zypper": "tigervnc", "pacman": "tigervnc", "apk": "tigervnc"}[m.name]
		if pkg == "" {
			pkg = "tigervnc"
		}
		o, err := installPkgs(ctx, strings.Fields(pkg)...)
		b.WriteString(o)
		if err != nil || xvncBin() == "" {
			return nil, b.String(), fmt.Errorf("installing TigerVNC failed: %v", err)
		}
	}
	// Desktop session command (install Plasma's X11 session if only Wayland is present)
	session := ""
	for _, s := range x11Sessions {
		if have(s.bin) {
			session = s.bin
			break
		}
	}
	if session == "" && (have("plasmashell") || have("startplasma-wayland")) {
		o, err := installPkgs(ctx, "plasma-x11-session")
		b.WriteString(o)
		if err != nil || !have("startplasma-x11") {
			return nil, b.String(), fmt.Errorf("could not install the Plasma X11 session (package plasma-x11-session): %v", err)
		}
		session = "startplasma-x11"
	}
	sessPath, _ := exec.LookPath(session)
	u, err := desktopUser(ctx)
	if err != nil {
		return nil, b.String(), err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)

	// stable display / port (reuse previous ones)
	st := loadVdesk()
	if st == nil || st.User != u.Username {
		st = &vdeskState{User: u.Username}
		for d := 21; d < 99; d++ {
			if _, err := os.Stat(fmt.Sprintf("/tmp/.X11-unix/X%d", d)); err == nil {
				continue
			}
			if portOpen(5900 + d) {
				continue
			}
			st.Display, st.Port = d, 5900+d
			break
		}
		if st.Display == 0 {
			return nil, b.String(), errors.New("no free X display found")
		}
	}
	st.Session = sessPath
	run(ctx, "systemctl", "stop", "poskill-vdesktop")

	// VNC password file, owned by the user
	pwDir := filepath.Join(u.HomeDir, ".config", "poskillrmm")
	os.MkdirAll(pwDir, 0o700)
	os.Chown(filepath.Dir(pwDir), uid, gid)
	os.Chown(pwDir, uid, gid)
	pwFile := filepath.Join(pwDir, "vncpasswd")
	cmd := exec.CommandContext(ctx, vncPasswdBin(), "-f")
	cmd.Stdin = strings.NewReader(pass + "\n" + pass + "\n")
	enc, err := cmd.Output()
	if err != nil || len(enc) == 0 {
		return nil, b.String(), fmt.Errorf("vncpasswd failed: %v", err)
	}
	if err := os.WriteFile(pwFile, enc, 0o600); err != nil {
		return nil, b.String(), err
	}
	os.Chown(pwFile, uid, gid)

	// launcher script: Xvnc on localhost + the desktop with its own D-Bus session,
	// so it does not interfere with the user's physical (e.g. Wayland) session.
	script := fmt.Sprintf(`#!/bin/sh
# PoskillRMM virtual desktop (generated)
D=%d
PORT=%d
rm -f /tmp/.X$D-lock /tmp/.X11-unix/X$D 2>/dev/null
%s :$D -rfbport $PORT -localhost=1 -SecurityTypes VncAuth -PasswordFile %q -geometry 1920x1080 -depth 24 -AlwaysShared -desktop "PoskillRMM virtual desktop" &
XPID=$!
i=0; while [ ! -e /tmp/.X11-unix/X$D ] && [ $i -lt 50 ]; do sleep 0.2; i=$((i+1)); done
unset WAYLAND_DISPLAY DBUS_SESSION_BUS_ADDRESS SESSION_MANAGER
export DISPLAY=:$D XDG_SESSION_TYPE=x11 XDG_SESSION_CLASS=user
cd "$HOME"
dbus-run-session -- %s
kill $XPID 2>/dev/null
`, st.Display, st.Port, xvncBin(), pwFile, sessPath)
	os.MkdirAll(filepath.Dir(vdeskScript), 0o755)
	if err := os.WriteFile(vdeskScript, []byte(script), 0o755); err != nil {
		return nil, b.String(), err
	}
	unit := fmt.Sprintf(`[Unit]
Description=PoskillRMM virtual desktop (%s, display :%d, localhost:%d)
After=network.target systemd-user-sessions.service

[Service]
User=%s
PAMName=login
Environment=HOME=%s
WorkingDirectory=%s
ExecStart=%s
Restart=always
RestartSec=3
KillMode=control-group

[Install]
WantedBy=multi-user.target
`, u.Username, st.Display, st.Port, u.Username, u.HomeDir, u.HomeDir, vdeskScript)
	if err := os.WriteFile(vdeskUnit, []byte(unit), 0o644); err != nil {
		return nil, b.String(), err
	}
	sb, _ := json.Marshal(st)
	os.WriteFile(vdeskStatePath(), sb, 0o600)
	run(ctx, "systemctl", "daemon-reload")
	run(ctx, "systemctl", "enable", "poskill-vdesktop")
	if o, err := run(ctx, "systemctl", "restart", "poskill-vdesktop"); err != nil {
		return nil, b.String() + o, err
	}
	for i := 0; i < 20 && !portOpen(st.Port); i++ {
		time.Sleep(500 * time.Millisecond)
	}
	if !portOpen(st.Port) {
		lg, _ := run(ctx, "journalctl", "-u", "poskill-vdesktop", "-n", "25", "--no-pager")
		return nil, b.String() + lg, errors.New("virtual desktop did not start")
	}
	fmt.Fprintf(&b, "\nVirtual desktop for %s running (display :%d, 127.0.0.1:%d, session %s).", u.Username, st.Display, st.Port, filepath.Base(sessPath))
	return map[string]any{"port": st.Port, "display": st.Display, "user": u.Username}, b.String(), nil
}

// removeVdesktop stops and removes the virtual desktop service.
func removeVdesktop(ctx context.Context) (string, error) {
	run(ctx, "systemctl", "disable", "--now", "poskill-vdesktop")
	os.Remove(vdeskUnit)
	os.Remove(vdeskScript)
	os.Remove(vdeskStatePath())
	run(ctx, "systemctl", "daemon-reload")
	return "Virtual desktop removed.", nil
}
