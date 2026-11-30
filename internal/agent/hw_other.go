//go:build !linux && !windows && !darwin

package agent

import "os"

type hwInfo struct{ manufacturer, model, serial, bios, uuid string }

func hardwareInfo() hwInfo { return hwInfo{} }
func containerID() string  { return "" }
func hasLocalIPMI() bool {
	_, err := os.Stat("/dev/ipmi0")
	return err == nil
}
