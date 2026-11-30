//go:build !linux && !darwin && !windows

package agent

import "errors"

func InstallService() error {
	return errors.New("service install not supported on this OS; run 'poskill-agent run' from your init system")
}
func Uninstall(purge bool) error { return errors.New("not supported on this OS") }
