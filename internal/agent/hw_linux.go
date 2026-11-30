package agent

import (
	"os"
	"strings"
)

type hwInfo struct{ manufacturer, model, serial, bios, uuid string }

func readSys(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func hardwareInfo() hwInfo {
	d := "/sys/class/dmi/id/"
	return hwInfo{
		manufacturer: readSys(d + "sys_vendor"),
		model:        readSys(d + "product_name"),
		serial:       readSys(d + "product_serial"),
		bios:         strings.TrimSpace(readSys(d+"bios_vendor") + " " + readSys(d+"bios_version")),
		uuid:         readSys(d + "product_uuid"),
	}
}

func containerID() string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		h, _ := os.Hostname()
		return h
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		h, _ := os.Hostname()
		return h
	}
	cg := readSys("/proc/1/cgroup")
	for _, k := range []string{"docker", "kubepods", "lxc", "containerd", "libpod"} {
		if strings.Contains(cg, k) {
			h, _ := os.Hostname()
			return h
		}
	}
	if v := readSys("/proc/1/environ"); strings.Contains(v, "container=lxc") || strings.Contains(v, "container=") {
		h, _ := os.Hostname()
		return h
	}
	return ""
}

func hasLocalIPMI() bool {
	for _, p := range []string{"/dev/ipmi0", "/dev/ipmi/0", "/dev/ipmidev/0"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}
