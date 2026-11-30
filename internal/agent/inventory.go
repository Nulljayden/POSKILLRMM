package agent

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
)

// Hooks filled in by optional features.
var (
	guestsHook      func() []proto.Guest
	pkgManagersHook func() []string
)

func CollectInventory() proto.Inventory {
	inv := proto.Inventory{OS: runtime.GOOS, Arch: runtime.GOARCH, Extra: map[string]string{}}
	if hi, err := host.Info(); err == nil {
		inv.Hostname = hi.Hostname
		inv.Platform = hi.Platform
		inv.PlatformFamily = hi.PlatformFamily
		inv.PlatformVersion = hi.PlatformVersion
		inv.Kernel = hi.KernelVersion
		inv.BootTime = hi.BootTime
		inv.HWUUID = strings.ToLower(hi.HostID)
		if hi.VirtualizationRole == "guest" {
			inv.Virtualization = hi.VirtualizationSystem
		}
	}
	if inv.Hostname == "" {
		inv.Hostname, _ = os.Hostname()
	}
	if ci, err := cpu.Info(); err == nil && len(ci) > 0 {
		inv.CPUModel = strings.TrimSpace(ci[0].ModelName)
	}
	inv.CPUCores, _ = cpu.Counts(false)
	inv.CPUThreads, _ = cpu.Counts(true)
	if vm, err := mem.VirtualMemory(); err == nil {
		inv.MemTotal = vm.Total
	}
	if ifs, err := net.Interfaces(); err == nil {
		for _, i := range ifs {
			isLo := false
			for _, f := range i.Flags {
				if f == "loopback" {
					isLo = true
				}
			}
			if isLo {
				continue
			}
			if i.HardwareAddr != "" {
				inv.MACs = append(inv.MACs, strings.ToLower(i.HardwareAddr))
			}
			for _, a := range i.Addrs {
				ip := a.Addr
				if idx := strings.Index(ip, "/"); idx > 0 {
					ip = ip[:idx]
				}
				if strings.HasPrefix(ip, "fe80") {
					continue
				}
				inv.IPs = append(inv.IPs, ip)
			}
		}
	}
	inv.Disks = collectDisks()
	hw := hardwareInfo()
	inv.Manufacturer, inv.Model, inv.Serial, inv.BIOS = hw.manufacturer, hw.model, hw.serial, hw.bios
	if hw.uuid != "" {
		inv.HWUUID = strings.ToLower(hw.uuid)
	}
	inv.Kind = "host"
	if cid := containerID(); cid != "" {
		inv.Kind = "container"
		inv.ContainerID = cid
		if inv.Virtualization == "" {
			inv.Virtualization = "container"
		}
	} else if inv.Virtualization != "" || looksVirtual(hw.manufacturer+" "+hw.model) {
		inv.Kind = "vm"
		if inv.Virtualization == "" {
			inv.Virtualization = hw.model
		}
	}
	inv.HasLocalIPMI = hasLocalIPMI()
	if pkgManagersHook != nil {
		inv.PkgManagers = pkgManagersHook()
	}
	if guestsHook != nil {
		inv.Guests = guestsHook()
	}
	return inv
}

func looksVirtual(s string) bool {
	s = strings.ToLower(s)
	for _, k := range []string{"vmware", "virtualbox", "kvm", "qemu", "hyper-v", "virtual machine", "xen", "bochs", "parallels", "proxmox"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func collectDisks() []proto.DiskInfo {
	parts, err := disk.Partitions(false)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []proto.DiskInfo
	skipFS := map[string]bool{"tmpfs": true, "devtmpfs": true, "squashfs": true, "overlay": true, "proc": true, "sysfs": true, "devfs": true, "autofs": true, "nsfs": true, "efivarfs": true, "ramfs": true}
	for _, p := range parts {
		if skipFS[p.Fstype] || seen[p.Device+p.Mountpoint] {
			continue
		}
		if strings.HasPrefix(p.Mountpoint, "/snap/") || strings.HasPrefix(p.Mountpoint, "/System/Volumes/") && p.Mountpoint != "/System/Volumes/Data" {
			continue
		}
		seen[p.Device+p.Mountpoint] = true
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		u, err := disk.UsageWithContext(ctx, p.Mountpoint)
		cancel()
		if err != nil || u.Total == 0 {
			continue
		}
		out = append(out, proto.DiskInfo{Mount: p.Mountpoint, Device: p.Device, FS: p.Fstype, Total: u.Total, Used: u.Used, Pct: u.UsedPercent})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mount < out[j].Mount })
	return out
}
