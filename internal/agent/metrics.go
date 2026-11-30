package agent

import (
	"sync"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/shirou/gopsutil/v4/sensors"
)

var (
	metricsMu sync.Mutex
	lastNetT  time.Time
	lastRx    uint64
	lastTx    uint64
	lastDiskR uint64
	lastDiskW uint64
)

func CollectMetrics() proto.Metrics {
	metricsMu.Lock()
	defer metricsMu.Unlock()
	m := proto.Metrics{TS: time.Now().Unix()}
	if p, err := cpu.Percent(0, false); err == nil && len(p) > 0 {
		m.CPU = p[0]
	}
	if p, err := cpu.Percent(0, true); err == nil {
		m.PerCPU = p
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		m.MemUsed, m.MemTotal, m.MemPct = vm.Used, vm.Total, vm.UsedPercent
	}
	if sw, err := mem.SwapMemory(); err == nil {
		m.SwapPct = sw.UsedPercent
	}
	m.Disks = collectDisks()
	for _, d := range m.Disks {
		if d.Pct > m.DiskPct {
			m.DiskPct = d.Pct
		}
	}
	now := time.Now()
	var rx, tx uint64
	if io, err := net.IOCounters(false); err == nil && len(io) > 0 {
		rx, tx = io[0].BytesRecv, io[0].BytesSent
	}
	var dr, dw uint64
	if dio, err := disk.IOCounters(); err == nil {
		for _, d := range dio {
			dr += d.ReadBytes
			dw += d.WriteBytes
		}
	}
	if !lastNetT.IsZero() {
		dt := now.Sub(lastNetT).Seconds()
		if dt > 0 {
			if rx >= lastRx {
				m.NetRx = float64(rx-lastRx) / dt
			}
			if tx >= lastTx {
				m.NetTx = float64(tx-lastTx) / dt
			}
			if dr >= lastDiskR {
				m.DiskR = float64(dr-lastDiskR) / dt
			}
			if dw >= lastDiskW {
				m.DiskW = float64(dw-lastDiskW) / dt
			}
		}
	}
	lastNetT, lastRx, lastTx, lastDiskR, lastDiskW = now, rx, tx, dr, dw
	if l, err := load.Avg(); err == nil {
		m.Load1, m.Load5, m.Load15 = l.Load1, l.Load5, l.Load15
	}
	if pids, err := process.Pids(); err == nil {
		m.Procs = len(pids)
	}
	if ts, err := sensors.SensorsTemperatures(); err == nil {
		for _, t := range ts {
			if t.Temperature > m.Temp && t.Temperature < 150 {
				m.Temp = t.Temperature
			}
		}
	}
	if up, err := host.Uptime(); err == nil {
		m.Uptime = up
	}
	if us, err := host.Users(); err == nil {
		m.Users = len(us)
	}
	return m
}
