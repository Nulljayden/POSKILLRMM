package agent

import (
	"fmt"
	"os"
	"os/exec"
)

// Preferred install location; on appliances with a read-only /usr (TrueNAS
// SCALE 24.04+, some immutable distros) we fall back to /var/lib.
const (
	installBinUsr = "/usr/local/bin/poskill-agent"
	installBinVar = "/var/lib/poskillrmm/poskill-agent"
	systemdUnit   = "/etc/systemd/system/poskill-agent.service"
	openrcInit    = "/etc/init.d/poskill-agent"
)

func InstallService() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("must run as root")
	}
	installBin := installBinUsr
	if err := copySelf(installBin); err != nil {
		installBin = installBinVar
		if err2 := copySelf(installBin); err2 != nil {
			return fmt.Errorf("copy agent binary: %v; %v", err, err2)
		}
		fmt.Printf("%s is not writable (read-only /usr?), installed to %s\n", installBinUsr, installBin)
	}
	if _, err := exec.LookPath("systemctl"); err == nil {
		unit := `[Unit]
Description=PoskillRMM Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=` + installBin + ` run
Restart=always
RestartSec=5
KillMode=process
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`
		if err := os.WriteFile(systemdUnit, []byte(unit), 0o644); err != nil {
			return err
		}
		exec.Command("systemctl", "daemon-reload").Run()
		if out, err := exec.Command("systemctl", "enable", "--now", "poskill-agent").CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl: %v: %s", err, out)
		}
		exec.Command("systemctl", "restart", "poskill-agent").Run()
		return nil
	}
	if _, err := exec.LookPath("rc-service"); err == nil {
		script := `#!/sbin/openrc-run
name="PoskillRMM Agent"
command="` + installBin + `"
command_args="run"
command_background=true
pidfile="/run/poskill-agent.pid"
supervisor=supervise-daemon
respawn_delay=5
depend() { need net; }
`
		if err := os.WriteFile(openrcInit, []byte(script), 0o755); err != nil {
			return err
		}
		exec.Command("rc-update", "add", "poskill-agent", "default").Run()
		exec.Command("rc-service", "poskill-agent", "restart").Run()
		return nil
	}
	return fmt.Errorf("no systemd or OpenRC found; run '%s run' from your init system", installBin)
}

func Uninstall(purge bool) error {
	if _, err := exec.LookPath("systemctl"); err == nil {
		exec.Command("systemctl", "disable", "poskill-agent").Run()
		os.Remove(systemdUnit)
		exec.Command("systemctl", "daemon-reload").Run()
	}
	if _, err := os.Stat(openrcInit); err == nil {
		exec.Command("rc-update", "del", "poskill-agent").Run()
		os.Remove(openrcInit)
	}
	os.Remove(installBinUsr)
	os.Remove(installBinVar)
	if purge {
		os.RemoveAll(ConfigDir())
	}
	// stop last, since this may be us
	exec.Command("systemctl", "stop", "poskill-agent").Run()
	exec.Command("rc-service", "poskill-agent", "stop").Run()
	return nil
}
