package agent

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

type hwInfo struct{ manufacturer, model, serial, bios, uuid string }

func hardwareInfo() hwInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "system_profiler", "SPHardwareDataType", "-json").Output()
	if err != nil {
		return hwInfo{manufacturer: "Apple"}
	}
	var r struct {
		SPHardwareDataType []map[string]any `json:"SPHardwareDataType"`
	}
	json.Unmarshal(out, &r)
	h := hwInfo{manufacturer: "Apple"}
	if len(r.SPHardwareDataType) > 0 {
		m := r.SPHardwareDataType[0]
		s := func(k string) string { v, _ := m[k].(string); return v }
		h.model = s("machine_model")
		if n := s("machine_name"); n != "" {
			h.model = n + " (" + h.model + ")"
		}
		h.serial = s("serial_number")
		h.bios = s("boot_rom_version")
		h.uuid = s("platform_UUID")
	}
	return h
}

func containerID() string { return "" }
func hasLocalIPMI() bool  { return false }
