// Package proto defines the wire protocol shared by the PoskillRMM server and agent.
//
// Control channel: JSON messages (Msg) carried over a WebSocket (default, fastest)
// or HTTPS long-polling (fallback for networks that block WebSockets).
//
// Streams (terminal, file transfer, TCP tunnels, IPMI SOL): the server asks the
// agent to "dial back" a dedicated stream connection, carried over a WebSocket
// (default) or a pair of streaming HTTPS requests using length-prefixed frames.
// Either way the agent only ever makes OUTBOUND connections, so no port forwards
// are needed on the managed device's network.
package proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

const Version = "1.0.0"

// Message types.
const (
	TypeHello     = "hello"     // agent -> server: identification + inventory
	TypeWelcome   = "welcome"   // server -> agent: policy
	TypePolicy    = "policy"    // server -> agent: updated policy
	TypeRPC       = "rpc"       // either direction: request
	TypeResult    = "res"       // either direction: response
	TypeMetrics   = "metrics"   // agent -> server: metrics sample
	TypeInventory = "inventory" // agent -> server: refreshed inventory
	TypeEvent     = "event"     // agent -> server: async event
	TypePing      = "ping"
	TypePong      = "pong"
)

// Msg is a control-channel message.
type Msg struct {
	Type   string          `json:"t"`
	ID     string          `json:"id,omitempty"`
	Method string          `json:"m,omitempty"`
	Data   json.RawMessage `json:"d,omitempty"`
	Error  string          `json:"e,omitempty"`
}

// Features an agent can be built with / allowed to use.
var AllFeatures = []string{
	"metrics", "terminal", "files", "software", "scripts", "backstage",
	"speedtest", "ipmi", "tunnel", "virt", "update",
}

// FeatureInfo describes a feature for UIs and builders.
var FeatureInfo = map[string]string{
	"metrics":   "CPU / RAM / disk / network / temperature monitoring (always built in)",
	"terminal":  "Remote root shell (PTY / ConPTY)",
	"files":     "File browser, upload and download",
	"software":  "Installed software inventory, install / remove / update via native package managers",
	"scripts":   "Run scripts (bash, sh, PowerShell, cmd, Python) for automation",
	"backstage": "Background tools: processes, services, event logs, network connections, sessions",
	"speedtest": "Internet speed tests",
	"ipmi":      "IPMI / Redfish BMC control (power, sensors, SEL, Serial-over-LAN), in-band or as LAN proxy",
	"tunnel":    "TCP tunnels (SSH, RDP, VNC, SMB, HTTP...) through the agent, incl. in-browser VNC",
	"virt":      "VM / container inventory and control (Docker, Podman, libvirt, Proxmox, LXC, Hyper-V)",
	"update":    "Self-update and remote uninstall",
}

// Hello is sent by the agent when a control channel opens.
type Hello struct {
	DeviceID      string    `json:"device_id"`
	AgentVersion  string    `json:"agent_version"`
	Features      []string  `json:"features"` // compiled-in features
	LocalDisabled []string  `json:"local_disabled,omitempty"`
	Transport     string    `json:"transport"`
	Inventory     Inventory `json:"inventory"`
}

// Inventory describes a device.
type Inventory struct {
	Hostname        string            `json:"hostname"`
	OS              string            `json:"os"`
	Platform        string            `json:"platform"`
	PlatformFamily  string            `json:"platform_family"`
	PlatformVersion string            `json:"platform_version"`
	Kernel          string            `json:"kernel"`
	Arch            string            `json:"arch"`
	Kind            string            `json:"kind"` // host | vm | container
	Virtualization  string            `json:"virtualization,omitempty"`
	HWUUID          string            `json:"hw_uuid,omitempty"`
	ContainerID     string            `json:"container_id,omitempty"`
	CPUModel        string            `json:"cpu_model"`
	CPUCores        int               `json:"cpu_cores"`
	CPUThreads      int               `json:"cpu_threads"`
	MemTotal        uint64            `json:"mem_total"`
	BootTime        uint64            `json:"boot_time"`
	IPs             []string          `json:"ips"`
	MACs            []string          `json:"macs"`
	Disks           []DiskInfo        `json:"disks"`
	Manufacturer    string            `json:"manufacturer,omitempty"`
	Model           string            `json:"model,omitempty"`
	Serial          string            `json:"serial,omitempty"`
	BIOS            string            `json:"bios,omitempty"`
	HasLocalIPMI    bool              `json:"has_local_ipmi"`
	PkgManagers     []string          `json:"pkg_managers,omitempty"`
	Guests          []Guest           `json:"guests,omitempty"`
	Extra           map[string]string `json:"extra,omitempty"`
}

type DiskInfo struct {
	Mount  string  `json:"mount"`
	Device string  `json:"device"`
	FS     string  `json:"fs"`
	Total  uint64  `json:"total"`
	Used   uint64  `json:"used"`
	Pct    float64 `json:"pct"`
}

// Guest is a VM or container running on a host.
type Guest struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Type  string   `json:"type"` // docker, podman, libvirt, qemu(proxmox), lxc, hyperv
	State string   `json:"state"`
	Image string   `json:"image,omitempty"`
	UUID  string   `json:"uuid,omitempty"`
	MACs  []string `json:"macs,omitempty"`
}

// Metrics is a periodic sample.
type Metrics struct {
	TS       int64      `json:"ts"`
	CPU      float64    `json:"cpu"`
	PerCPU   []float64  `json:"per_cpu,omitempty"`
	MemUsed  uint64     `json:"mem_used"`
	MemTotal uint64     `json:"mem_total"`
	MemPct   float64    `json:"mem_pct"`
	SwapPct  float64    `json:"swap_pct"`
	DiskPct  float64    `json:"disk_pct"` // highest used % across mounts
	Disks    []DiskInfo `json:"disks,omitempty"`
	NetRx    float64    `json:"net_rx"` // bytes/s
	NetTx    float64    `json:"net_tx"`
	DiskR    float64    `json:"disk_r"` // bytes/s
	DiskW    float64    `json:"disk_w"`
	Load1    float64    `json:"load1"`
	Load5    float64    `json:"load5"`
	Load15   float64    `json:"load15"`
	Procs    int        `json:"procs"`
	Temp     float64    `json:"temp"` // hottest sensor °C, 0 if unknown
	Uptime   uint64     `json:"uptime"`
	Users    int        `json:"users"`
}

// Policy is pushed by the server and controls agent behaviour.
type Policy struct {
	Features          map[string]bool `json:"features"`
	MetricsInterval   int             `json:"metrics_interval"`   // seconds
	InventoryInterval int             `json:"inventory_interval"` // seconds
	Transport         string          `json:"transport"`          // auto | wss | https
	SpeedtestProvider string          `json:"speedtest_provider"` // auto | cloudflare | server
}

// Allowed reports whether a feature is permitted by policy.
func (p *Policy) Allowed(f string) bool {
	if f == "metrics" {
		return true
	}
	if p == nil || p.Features == nil {
		return false
	}
	return p.Features[f]
}

// StreamOpen asks the agent to dial back a stream.
type StreamOpen struct {
	SID       string          `json:"sid"`
	Kind      string          `json:"kind"`
	Params    json.RawMessage `json:"params"`
	Transport string          `json:"transport,omitempty"` // wss | https
}

// ---- Framing ----

// Frame types (match WebSocket opcodes).
const (
	FrameText   = 1
	FrameBinary = 2
)

// FrameConn is a message-oriented bidirectional stream.
type FrameConn interface {
	ReadFrame() (typ int, data []byte, err error)
	WriteFrame(typ int, data []byte) error
	Close() error
}

const maxFrame = 16 << 20

// WriteRawFrame writes a length-prefixed frame: [1 byte type][4 byte BE length][payload].
func WriteRawFrame(w io.Writer, typ int, data []byte) error {
	var hdr [5]byte
	hdr[0] = byte(typ)
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

// ReadRawFrame reads a length-prefixed frame.
func ReadRawFrame(r io.Reader) (int, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > maxFrame {
		return 0, nil, errors.New("frame too large")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return int(hdr[0]), buf, nil
}

// PipeFrameConn joins a reader (frames in) and a writer (frames out) into a FrameConn.
type PipeFrameConn struct {
	R       io.ReadCloser
	W       io.WriteCloser
	Flush   func()
	mu      sync.Mutex
	closed  sync.Once
	OnClose func()
}

func (p *PipeFrameConn) ReadFrame() (int, []byte, error) { return ReadRawFrame(p.R) }
func (p *PipeFrameConn) WriteFrame(typ int, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := WriteRawFrame(p.W, typ, data); err != nil {
		return err
	}
	if p.Flush != nil {
		p.Flush()
	}
	return nil
}
func (p *PipeFrameConn) Close() error {
	p.closed.Do(func() {
		p.R.Close()
		p.W.Close()
		if p.OnClose != nil {
			p.OnClose()
		}
	})
	return nil
}

// JSON helper.
func MustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
