//go:build !no_software

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Quick-install catalog: curated applications that are installed AND
// configured to work with PoskillRMM (e.g. a VNC server bound to localhost so
// it is only reachable through the agent's tunnel).
func init() {
	register("software", map[string]rpcFunc{
		"apps.catalog": appsCatalog,
		"apps.install": appsInstall,
	}, nil)
}

type appInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Supported   bool   `json:"supported"`
	Installed   bool   `json:"installed"`
	Note        string `json:"note,omitempty"`
}

func portOpen(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err == nil {
		c.Close()
		return true
	}
	return false
}

func linuxHasDesktop() bool {
	m, _ := filepath.Glob("/tmp/.X11-unix/X*")
	return len(m) > 0
}

func appsCatalog(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	osn := runtime.GOOS
	vnc := appInfo{ID: "vnc", Name: "VNC server", Description: "Remote desktop in the browser (Remote access tab). Listens on localhost only — reachable solely through the agent tunnel.", Supported: true, Installed: portOpen(5900)}
	switch osn {
	case "linux":
		vnc.Note = "x11vnc sharing the physical X11 desktop (:0). Wayland sessions and headless servers have no desktop to share."
		if !linuxHasDesktop() {
			vnc.Supported, vnc.Note = false, "No X11 desktop found on this machine (headless or Wayland) — use the terminal instead."
		}
	case "windows":
		vnc.Note = "TightVNC server as a Windows service (via winget or Chocolatey)."
	case "darwin":
		vnc.Note = "Enables macOS Screen Sharing with a VNC password. macOS 12.1+ may require approving control once on the Mac."
	default:
		vnc.Supported = false
	}
	ssh := appInfo{ID: "ssh", Name: "OpenSSH server", Description: "SSH / SFTP access (use through a tunnel for native clients like WinSCP / PuTTY).", Supported: true, Installed: portOpen(22)}
	ipmi := appInfo{ID: "ipmitool", Name: "ipmitool", Description: "Needed for IPMI lanplus/lan and Serial-over-LAN when this agent proxies BMCs.", Supported: osn != "windows", Installed: have("ipmitool")}
	smart := appInfo{ID: "smartmontools", Name: "smartmontools", Description: "Disk health (SMART) — smartctl.", Supported: true, Installed: have("smartctl") || have("smartctl.exe")}
	iperf := appInfo{ID: "iperf3", Name: "iperf3", Description: "LAN throughput testing.", Supported: osn != "windows", Installed: have("iperf3")}
	return []appInfo{vnc, ssh, ipmi, smart, iperf}, nil
}

type appParams struct {
	App      string `json:"app"`
	Password string `json:"password"`
	Port     int    `json:"port"`
}

var vncPassRe = regexp.MustCompile(`^[A-Za-z0-9]{6,8}$`)

func appsInstall(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p appParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	var out string
	var err error
	res := map[string]any{"app": p.App}
	switch p.App {
	case "vnc":
		if !vncPassRe.MatchString(p.Password) {
			return nil, errors.New("VNC password must be 6-8 letters/digits")
		}
		out, err = installVNC(cctx, p.Password)
		res["port"] = 5900
	case "ssh":
		out, err = installSSH(cctx)
		res["port"] = 22
	case "ipmitool", "smartmontools", "iperf3":
		out, err = installPkgApp(cctx, p.App)
	default:
		return nil, fmt.Errorf("unknown app %q", p.App)
	}
	if len(out) > 100000 {
		out = out[len(out)-100000:]
	}
	res["output"] = out
	if err != nil {
		res["error"] = err.Error()
		return res, nil
	}
	res["ok"] = true
	return res, nil
}

// installPkgs installs packages with the native package manager.
func installPkgs(ctx context.Context, names ...string) (string, error) {
	m, err := getManager("")
	if err != nil {
		return "", err
	}
	if m.name == "apt" {
		run(ctx, "apt-get", "update", "-qq")
	}
	return m.install(ctx, names)
}

func installPkgApp(ctx context.Context, app string) (string, error) {
	switch runtime.GOOS {
	case "windows":
		if app == "smartmontools" {
			if p := wingetPath(); p != "" {
				return run(ctx, p, append([]string{"install", "--id", "smartmontools.smartmontools", "-e", "--silent", "--accept-package-agreements", "--scope", "machine"}, wingetCommon...)...)
			}
			if have("choco.exe") {
				return run(ctx, "choco.exe", "install", "-y", "--no-progress", "smartmontools")
			}
			return "", errors.New("winget or Chocolatey is required")
		}
		return "", errors.New("not available on Windows")
	case "darwin":
		return brewRun(ctx, "install", app)
	}
	return installPkgs(ctx, app)
}

func installSSH(ctx context.Context) (string, error) {
	switch runtime.GOOS {
	case "windows":
		return runPS(ctx, `$c = Get-WindowsCapability -Online -Name OpenSSH.Server* | Select-Object -First 1; if ($c.State -ne 'Installed') { Add-WindowsCapability -Online -Name $c.Name | Out-String }; Set-Service sshd -StartupType Automatic; Start-Service sshd; 'OpenSSH server running'`)
	case "darwin":
		return run(ctx, "systemsetup", "-setremotelogin", "on")
	}
	pkg := "openssh-server"
	if m, err := getManager(""); err == nil && (m.name == "pacman" || m.name == "apk") {
		pkg = "openssh"
	}
	out, err := installPkgs(ctx, pkg)
	if err != nil {
		return out, err
	}
	for _, svc := range []string{"ssh", "sshd"} {
		if o, err := run(ctx, "systemctl", "enable", "--now", svc); err == nil {
			return out + o + "\nSSH server enabled (" + svc + ")", nil
		}
		if o, err := run(ctx, "rc-update", "add", svc); err == nil {
			o2, _ := run(ctx, "rc-service", svc, "start")
			return out + o + o2, nil
		}
	}
	return out, nil
}

func installVNC(ctx context.Context, pass string) (string, error) {
	switch runtime.GOOS {
	case "linux":
		return installVNCLinux(ctx, pass)
	case "windows":
		return installVNCWindows(ctx, pass)
	case "darwin":
		ks := "/System/Library/CoreServices/RemoteManagement/ARDAgent.app/Contents/Resources/kickstart"
		return run(ctx, ks, "-activate", "-configure", "-access", "-on", "-clientopts", "-setvnclegacy", "-vnclegacy", "yes",
			"-setvncpw", "-vncpw", pass, "-restart", "-agent", "-privs", "-all")
	}
	return "", errUnsupported
}

const vncUnit = `[Unit]
Description=PoskillRMM VNC (x11vnc, localhost only)
After=display-manager.service graphical.target

[Service]
ExecStart=/usr/bin/x11vnc -display :0 -auth guess -forever -shared -localhost -rfbport 5900 -rfbauth /etc/poskillrmm/vnc.pass -noxdamage -o /var/log/poskill-vnc.log
Restart=always
RestartSec=5

[Install]
WantedBy=graphical.target
`

func installVNCLinux(ctx context.Context, pass string) (string, error) {
	if !linuxHasDesktop() {
		return "", errors.New("no X11 desktop on this machine (headless server or Wayland session) — nothing to share over VNC")
	}
	var b strings.Builder
	if !have("x11vnc") {
		o, err := installPkgs(ctx, "x11vnc")
		b.WriteString(o)
		if err != nil {
			return b.String(), fmt.Errorf("installing x11vnc failed (on RHEL/Rocky/Alma enable EPEL first): %w", err)
		}
	}
	os.MkdirAll(ConfigDir(), 0o700)
	if o, err := run(ctx, "x11vnc", "-storepasswd", pass, filepath.Join(ConfigDir(), "vnc.pass")); err != nil {
		return b.String() + o, err
	}
	if !have("systemctl") {
		return b.String(), errors.New("x11vnc installed, but no systemd to run it as a service")
	}
	if err := os.WriteFile("/etc/systemd/system/poskill-vnc.service", []byte(vncUnit), 0o644); err != nil {
		return b.String(), err
	}
	run(ctx, "systemctl", "daemon-reload")
	run(ctx, "systemctl", "restart", "poskill-vnc")
	o, err := run(ctx, "systemctl", "enable", "--now", "poskill-vnc")
	b.WriteString(o)
	time.Sleep(3 * time.Second)
	if !portOpen(5900) {
		st, _ := run(ctx, "systemctl", "status", "poskill-vnc", "--no-pager")
		return b.String() + st, errors.New("x11vnc did not start — see /var/log/poskill-vnc.log (Wayland login screens are not supported)")
	}
	b.WriteString("\nVNC server running on 127.0.0.1:5900")
	return b.String(), err
}

func installVNCWindows(ctx context.Context, pass string) (string, error) {
	// TightVNC MSI properties: service mode, VNC password, loopback only.
	props := "ADDLOCAL=Server SERVER_REGISTER_AS_SERVICE=1 SERVER_ADD_FIREWALL_EXCEPTION=0 SERVER_ALLOW_SAS=1 " +
		"SET_USEVNCAUTHENTICATION=1 VALUE_OF_USEVNCAUTHENTICATION=1 SET_PASSWORD=1 VALUE_OF_PASSWORD=" + pass + " " +
		"SET_ALLOWLOOPBACK=1 VALUE_OF_ALLOWLOOPBACK=1 SET_LOOPBACKONLY=1 VALUE_OF_LOOPBACKONLY=1 " +
		"SET_USECONTROLAUTHENTICATION=1 VALUE_OF_USECONTROLAUTHENTICATION=1 SET_CONTROLPASSWORD=1 VALUE_OF_CONTROLPASSWORD=" + pass
	var out string
	var err error
	if p := wingetPath(); p != "" {
		out, err = run(ctx, p, append([]string{"install", "--id", "GlavSoft.TightVNC", "-e", "--silent", "--accept-package-agreements", "--scope", "machine", "--override", "/quiet /norestart " + props}, wingetCommon...)...)
		if err != nil && strings.Contains(strings.ToLower(out), "already installed") {
			err = nil
		}
	} else if have("choco.exe") {
		out, err = run(ctx, "choco.exe", "install", "-y", "--no-progress", "tightvnc", "--install-arguments", props)
	} else {
		return "", errors.New("winget or Chocolatey is required to install TightVNC")
	}
	if err != nil {
		return out, err
	}
	// Re-apply settings in case TightVNC was already installed, then restart.
	o2, _ := runPS(ctx, `$k='HKLM:\SOFTWARE\TightVNC\Server'; if (Test-Path $k) { Set-ItemProperty $k LoopbackOnly 1 -Type DWord; Set-ItemProperty $k AllowLoopback 1 -Type DWord; Set-ItemProperty $k UseVncAuthentication 1 -Type DWord }; Restart-Service tvnserver -ErrorAction SilentlyContinue; Set-Service tvnserver -StartupType Automatic -ErrorAction SilentlyContinue; 'TightVNC configured (loopback only). If TightVNC was installed before, its existing password was kept.'`)
	return out + "\n" + o2, nil
}
