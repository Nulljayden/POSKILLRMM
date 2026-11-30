package agent

import (
	"fmt"
	"os"
	"os/exec"
)

const (
	installBin = "/usr/local/bin/poskill-agent"
	plistPath  = "/Library/LaunchDaemons/com.poskillrmm.agent.plist"
)

func InstallService() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("must run as root")
	}
	os.MkdirAll("/usr/local/bin", 0o755)
	if err := copySelf(installBin); err != nil {
		return err
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.poskillrmm.agent</string>
<key>ProgramArguments</key><array><string>` + installBin + `</string><string>run</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>UserName</key><string>root</string>
<key>StandardErrorPath</key><string>/var/log/poskill-agent.log</string>
<key>StandardOutPath</key><string>/var/log/poskill-agent.log</string>
<key>EnvironmentVariables</key><dict><key>PATH</key><string>/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin</string></dict>
</dict></plist>
`
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return err
	}
	exec.Command("launchctl", "bootout", "system/com.poskillrmm.agent").Run()
	if out, err := exec.Command("launchctl", "bootstrap", "system", plistPath).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl: %v: %s", err, out)
	}
	return nil
}

func Uninstall(purge bool) error {
	os.Remove(plistPath)
	os.Remove(installBin)
	if purge {
		os.RemoveAll(ConfigDir())
	}
	exec.Command("launchctl", "bootout", "system/com.poskillrmm.agent").Run()
	return nil
}
