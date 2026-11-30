//go:build !no_ipmi

package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// IPMI / BMC management. The agent can talk to:
//   - its own BMC in-band ("local", via /dev/ipmi0 + ipmitool), or
//   - any BMC on its LAN, acting as a proxy, via Redfish (HTTPS REST) or
//     IPMI-over-LAN (lanplus / lan, via ipmitool).
//
// "auto" probes the available protocols and picks the fastest that works.
func init() {
	register("ipmi", map[string]rpcFunc{
		"ipmi.probe":   ipmiProbe,
		"ipmi.power":   ipmiPower,
		"ipmi.sensors": ipmiSensors,
		"ipmi.sel":     ipmiSEL,
		"ipmi.fru":     ipmiFRU,
		"ipmi.bootdev": ipmiBootdev,
		"ipmi.raw":     ipmiRawCmd,
	}, map[string]streamFunc{
		"ipmi.sol": ipmiSOL,
	})
}

type ipmiTarget struct {
	Address  string `json:"address"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	Protocol string `json:"protocol"` // auto | redfish | lanplus | lan | local
	Action   string `json:"action"`
	Device   string `json:"device"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
	Args     string `json:"args"`
	Clear    bool   `json:"clear"`
}

var (
	protoCache   = map[string]cachedProto{}
	protoCacheMu sync.Mutex
)

type cachedProto struct {
	proto string
	at    time.Time
}

func parseTarget(raw json.RawMessage) (*ipmiTarget, error) {
	var t ipmiTarget
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	if t.Protocol == "" {
		t.Protocol = "auto"
	}
	if t.Address == "" && t.Protocol != "local" {
		if t.Protocol == "auto" && hasLocalIPMI() {
			t.Protocol = "local"
		} else {
			return nil, errors.New("BMC address required")
		}
	}
	if t.Address != "" && !regexp.MustCompile(`^[A-Za-z0-9.:\-\[\]]+$`).MatchString(t.Address) {
		return nil, errors.New("invalid BMC address")
	}
	return &t, nil
}

// resolveProtocol picks the protocol to use (cached for an hour).
func resolveProtocol(ctx context.Context, t *ipmiTarget) (string, error) {
	if t.Protocol != "auto" {
		return t.Protocol, nil
	}
	key := t.Address + "|" + t.Username
	protoCacheMu.Lock()
	c, ok := protoCache[key]
	protoCacheMu.Unlock()
	if ok && time.Since(c.at) < time.Hour {
		return c.proto, nil
	}
	results := probeAll(ctx, t)
	best, bestMs := "", 1e9
	for _, r := range results {
		if r.OK && r.Ms < bestMs {
			best, bestMs = r.Protocol, r.Ms
		}
	}
	if best == "" {
		return "", errors.New("no IPMI protocol reachable (tried redfish, lanplus, lan)")
	}
	protoCacheMu.Lock()
	protoCache[key] = cachedProto{best, time.Now()}
	protoCacheMu.Unlock()
	return best, nil
}

type probeResult struct {
	Protocol string  `json:"protocol"`
	OK       bool    `json:"ok"`
	Ms       float64 `json:"ms"`
	Error    string  `json:"error,omitempty"`
}

func probeAll(ctx context.Context, t *ipmiTarget) []probeResult {
	protos := []string{"redfish", "lanplus", "lan"}
	if t.Address == "" {
		protos = []string{"local"}
	}
	out := make([]probeResult, len(protos))
	var wg sync.WaitGroup
	for i, p := range protos {
		wg.Add(1)
		go func(i int, p string) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			tt := *t
			tt.Protocol = p
			start := time.Now()
			_, err := powerStatus(cctx, &tt)
			r := probeResult{Protocol: p, OK: err == nil, Ms: float64(time.Since(start).Milliseconds())}
			if err != nil {
				r.Error = err.Error()
			}
			out[i] = r
		}(i, p)
	}
	wg.Wait()
	return out
}

func ipmiProbe(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := parseTarget(raw)
	if err != nil {
		return nil, err
	}
	res := probeAll(ctx, t)
	best := ""
	bestMs := 1e9
	for _, r := range res {
		if r.OK && r.Ms < bestMs {
			best, bestMs = r.Protocol, r.Ms
		}
	}
	if best != "" {
		protoCacheMu.Lock()
		protoCache[t.Address+"|"+t.Username] = cachedProto{best, time.Now()}
		protoCacheMu.Unlock()
	}
	return map[string]any{"results": res, "best": best}, nil
}

// ---- ipmitool ----

func ipmitool(ctx context.Context, t *ipmiTarget, proto string, args ...string) (string, error) {
	if !have("ipmitool") {
		return "", errors.New("ipmitool is not installed on the agent host")
	}
	base := []string{}
	var env []string
	switch proto {
	case "local":
		base = []string{"-I", "open"}
	case "lan", "lanplus":
		base = []string{"-I", proto, "-H", t.Address, "-U", t.Username, "-E", "-N", "3", "-R", "2"}
		if t.Port > 0 && t.Port != 443 {
			base = append(base, "-p", strconv.Itoa(t.Port))
		}
		env = []string{"IPMI_PASSWORD=" + t.Password}
	default:
		return "", fmt.Errorf("protocol %s not handled by ipmitool", proto)
	}
	return runEnv(ctx, env, "ipmitool", append(base, args...)...)
}

// ---- Redfish ----

var redfishClient = &http.Client{
	Timeout: 20 * time.Second,
	// BMCs almost always use self-signed certificates.
	Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, Proxy: nil},
}

func rfURL(t *ipmiTarget, path string) string {
	host := t.Address
	if t.Port > 0 && t.Port != 623 {
		host = fmt.Sprintf("%s:%d", t.Address, t.Port)
	}
	if strings.HasPrefix(path, "http") {
		return path
	}
	return "https://" + host + path
}

func redfish(ctx context.Context, t *ipmiTarget, method, path string, body any) (map[string]any, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rfURL(t, path), rd)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(t.Username, t.Password)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := redfishClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("redfish %s %s: %s %s", method, path, resp.Status, strings.TrimSpace(string(b[:min(len(b), 300)])))
	}
	out := map[string]any{}
	if len(b) > 0 {
		json.Unmarshal(b, &out)
	}
	return out, nil
}

func rfMembers(m map[string]any) []string {
	var out []string
	if arr, ok := m["Members"].([]any); ok {
		for _, x := range arr {
			if mm, ok := x.(map[string]any); ok {
				if id, ok := mm["@odata.id"].(string); ok {
					out = append(out, id)
				}
			}
		}
	}
	return out
}

func rfFirst(ctx context.Context, t *ipmiTarget, coll string) (string, error) {
	m, err := redfish(ctx, t, "GET", coll, nil)
	if err != nil {
		return "", err
	}
	ms := rfMembers(m)
	if len(ms) == 0 {
		return "", errors.New("no members in " + coll)
	}
	return ms[0], nil
}

func str(m map[string]any, k string) string {
	if v, ok := m[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

// ---- operations ----

func powerStatus(ctx context.Context, t *ipmiTarget) (string, error) {
	switch t.Protocol {
	case "redfish":
		sys, err := rfFirst(ctx, t, "/redfish/v1/Systems")
		if err != nil {
			return "", err
		}
		m, err := redfish(ctx, t, "GET", sys, nil)
		if err != nil {
			return "", err
		}
		return strings.ToLower(str(m, "PowerState")), nil
	default:
		out, err := ipmitool(ctx, t, t.Protocol, "chassis", "power", "status")
		if err != nil {
			return "", err
		}
		s := strings.ToLower(strings.TrimSpace(out))
		s = strings.TrimPrefix(s, "chassis power is ")
		return s, nil
	}
}

func withProto(ctx context.Context, raw json.RawMessage) (*ipmiTarget, error) {
	t, err := parseTarget(raw)
	if err != nil {
		return nil, err
	}
	p, err := resolveProtocol(ctx, t)
	if err != nil {
		return nil, err
	}
	t.Protocol = p
	return t, nil
}

func ipmiPower(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := withProto(ctx, raw)
	if err != nil {
		return nil, err
	}
	if t.Action == "" || t.Action == "status" {
		st, err := powerStatus(ctx, t)
		return map[string]any{"state": st, "protocol": t.Protocol}, err
	}
	rfMap := map[string]string{"on": "On", "off": "ForceOff", "soft": "GracefulShutdown", "cycle": "PowerCycle", "reset": "ForceRestart"}
	rfType, ok := rfMap[t.Action]
	if !ok {
		return nil, errors.New("action must be status, on, off, soft, cycle or reset")
	}
	if t.Protocol == "redfish" {
		sys, err := rfFirst(ctx, t, "/redfish/v1/Systems")
		if err != nil {
			return nil, err
		}
		_, err = redfish(ctx, t, "POST", sys+"/Actions/ComputerSystem.Reset", map[string]string{"ResetType": rfType})
		if err != nil && rfType == "PowerCycle" {
			_, err = redfish(ctx, t, "POST", sys+"/Actions/ComputerSystem.Reset", map[string]string{"ResetType": "ForceRestart"})
		}
		return map[string]any{"ok": err == nil, "protocol": t.Protocol}, err
	}
	out, err := ipmitool(ctx, t, t.Protocol, "chassis", "power", t.Action)
	return map[string]any{"ok": err == nil, "output": out, "protocol": t.Protocol}, err
}

type sensor struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Unit   string `json:"unit"`
	Status string `json:"status"`
	Type   string `json:"type,omitempty"`
}

func ipmiSensors(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := withProto(ctx, raw)
	if err != nil {
		return nil, err
	}
	var res []sensor
	if t.Protocol == "redfish" {
		ch, err := rfFirst(ctx, t, "/redfish/v1/Chassis")
		if err != nil {
			return nil, err
		}
		if th, err := redfish(ctx, t, "GET", ch+"/Thermal", nil); err == nil {
			for _, k := range []string{"Temperatures", "Fans"} {
				arr, _ := th[k].([]any)
				for _, x := range arr {
					m, _ := x.(map[string]any)
					if m == nil {
						continue
					}
					s := sensor{Name: str(m, "Name"), Type: strings.TrimSuffix(k, "s")}
					if k == "Temperatures" {
						s.Value, s.Unit = str(m, "ReadingCelsius"), "°C"
					} else {
						s.Value, s.Unit = str(m, "Reading"), str(m, "ReadingUnits")
					}
					if st, ok := m["Status"].(map[string]any); ok {
						s.Status = str(st, "Health")
					}
					res = append(res, s)
				}
			}
		}
		if pw, err := redfish(ctx, t, "GET", ch+"/Power", nil); err == nil {
			arr, _ := pw["Voltages"].([]any)
			for _, x := range arr {
				m, _ := x.(map[string]any)
				if m == nil {
					continue
				}
				s := sensor{Name: str(m, "Name"), Value: str(m, "ReadingVolts"), Unit: "V", Type: "Voltage"}
				if st, ok := m["Status"].(map[string]any); ok {
					s.Status = str(st, "Health")
				}
				res = append(res, s)
			}
			pc, _ := pw["PowerControl"].([]any)
			for _, x := range pc {
				m, _ := x.(map[string]any)
				if m != nil {
					res = append(res, sensor{Name: str(m, "Name"), Value: str(m, "PowerConsumedWatts"), Unit: "W", Type: "Power"})
				}
			}
		}
		return map[string]any{"sensors": res, "protocol": t.Protocol}, nil
	}
	out, err := ipmitool(ctx, t, t.Protocol, "sensor")
	if err != nil && out == "" {
		return nil, err
	}
	for _, l := range lines(out) {
		f := strings.Split(l, "|")
		if len(f) < 4 {
			continue
		}
		v := strings.TrimSpace(f[1])
		if v == "na" {
			continue
		}
		res = append(res, sensor{Name: strings.TrimSpace(f[0]), Value: v, Unit: strings.TrimSpace(f[2]), Status: strings.TrimSpace(f[3])})
	}
	return map[string]any{"sensors": res, "protocol": t.Protocol}, nil
}

func ipmiSEL(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := withProto(ctx, raw)
	if err != nil {
		return nil, err
	}
	type ev struct {
		ID       string `json:"id"`
		Time     string `json:"time"`
		Severity string `json:"severity"`
		Message  string `json:"message"`
	}
	var res []ev
	if t.Protocol == "redfish" {
		var entries string
		for _, coll := range []string{"/redfish/v1/Managers", "/redfish/v1/Systems"} {
			mgr, err := rfFirst(ctx, t, coll)
			if err != nil {
				continue
			}
			ls, err := redfish(ctx, t, "GET", mgr+"/LogServices", nil)
			if err != nil {
				continue
			}
			for _, m := range rfMembers(ls) {
				if strings.Contains(strings.ToLower(m), "sel") || strings.Contains(strings.ToLower(m), "eventlog") || entries == "" {
					entries = m
				}
			}
			if entries != "" {
				break
			}
		}
		if entries == "" {
			return nil, errors.New("no Redfish log service found")
		}
		if t.Clear {
			_, err := redfish(ctx, t, "POST", entries+"/Actions/LogService.ClearLog", map[string]any{})
			return map[string]any{"ok": err == nil}, err
		}
		m, err := redfish(ctx, t, "GET", entries+"/Entries", nil)
		if err != nil {
			return nil, err
		}
		arr, _ := m["Members"].([]any)
		for _, x := range arr {
			e, _ := x.(map[string]any)
			if e != nil {
				res = append(res, ev{str(e, "Id"), str(e, "Created"), str(e, "Severity"), str(e, "Message")})
			}
		}
		return map[string]any{"events": res, "protocol": t.Protocol}, nil
	}
	if t.Clear {
		out, err := ipmitool(ctx, t, t.Protocol, "sel", "clear")
		return map[string]any{"ok": err == nil, "output": out}, err
	}
	out, err := ipmitool(ctx, t, t.Protocol, "sel", "elist")
	if err != nil && out == "" {
		return nil, err
	}
	for _, l := range lines(out) {
		f := strings.Split(l, "|")
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		if len(f) >= 5 {
			res = append(res, ev{f[0], f[1] + " " + f[2], f[len(f)-1], strings.Join(f[3:len(f)-1], " | ")})
		}
	}
	return map[string]any{"events": res, "protocol": t.Protocol}, nil
}

func ipmiFRU(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := withProto(ctx, raw)
	if err != nil {
		return nil, err
	}
	if t.Protocol == "redfish" {
		sys, err := rfFirst(ctx, t, "/redfish/v1/Systems")
		if err != nil {
			return nil, err
		}
		m, err := redfish(ctx, t, "GET", sys, nil)
		if err != nil {
			return nil, err
		}
		info := map[string]string{}
		for _, k := range []string{"Manufacturer", "Model", "SerialNumber", "SKU", "PartNumber", "BiosVersion", "HostName", "PowerState", "UUID"} {
			if v := str(m, k); v != "" {
				info[k] = v
			}
		}
		if ps, ok := m["ProcessorSummary"].(map[string]any); ok {
			info["Processors"] = str(ps, "Count") + "x " + str(ps, "Model")
		}
		if ms, ok := m["MemorySummary"].(map[string]any); ok {
			info["Memory (GiB)"] = str(ms, "TotalSystemMemoryGiB")
		}
		return map[string]any{"fru": info, "protocol": t.Protocol}, nil
	}
	out, err := ipmitool(ctx, t, t.Protocol, "fru", "print")
	info := map[string]string{}
	for _, l := range lines(out) {
		if i := strings.Index(l, ":"); i > 0 {
			k := strings.TrimSpace(l[:i])
			if _, dup := info[k]; !dup {
				info[k] = strings.TrimSpace(l[i+1:])
			}
		}
	}
	if len(info) == 0 && err != nil {
		return nil, err
	}
	return map[string]any{"fru": info, "protocol": t.Protocol}, nil
}

func ipmiBootdev(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := withProto(ctx, raw)
	if err != nil {
		return nil, err
	}
	rf := map[string]string{"pxe": "Pxe", "disk": "Hdd", "bios": "BiosSetup", "cdrom": "Cd", "none": "None"}
	target, ok := rf[t.Device]
	if !ok {
		return nil, errors.New("device must be pxe, disk, bios, cdrom or none")
	}
	if t.Protocol == "redfish" {
		sys, err := rfFirst(ctx, t, "/redfish/v1/Systems")
		if err != nil {
			return nil, err
		}
		_, err = redfish(ctx, t, "PATCH", sys, map[string]any{"Boot": map[string]string{"BootSourceOverrideTarget": target, "BootSourceOverrideEnabled": "Once"}})
		return map[string]any{"ok": err == nil}, err
	}
	out, err := ipmitool(ctx, t, t.Protocol, "chassis", "bootdev", t.Device)
	return map[string]any{"ok": err == nil, "output": out}, err
}

// ipmiRawCmd runs an arbitrary ipmitool sub-command (power users).
func ipmiRawCmd(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	t, err := withProto(ctx, raw)
	if err != nil {
		return nil, err
	}
	if t.Protocol == "redfish" {
		// treat args as a Redfish GET path
		path := strings.TrimSpace(t.Args)
		if !strings.HasPrefix(path, "/redfish/") {
			return nil, errors.New("for redfish, give a path starting with /redfish/")
		}
		return redfish(ctx, t, "GET", path, nil)
	}
	args := strings.Fields(t.Args)
	if len(args) == 0 {
		return nil, errors.New("no command")
	}
	out, err := ipmitool(ctx, t, t.Protocol, args...)
	return map[string]any{"output": out}, err
}

func ipmiSOL(ctx context.Context, a *Agent, raw json.RawMessage, fc proto.FrameConn) error {
	t, err := parseTarget(raw)
	if err != nil {
		return err
	}
	if t.Protocol == "auto" || t.Protocol == "redfish" || t.Protocol == "lan" {
		if t.Address == "" {
			t.Protocol = "local"
		} else {
			t.Protocol = "lanplus" // SOL requires IPMI v2.0
		}
	}
	if t.Protocol == "local" {
		return errors.New("Serial-over-LAN needs a BMC network address (lanplus)")
	}
	if !have("ipmitool") {
		return errors.New("ipmitool is not installed on the proxy agent")
	}
	ipmitool(ctx, t, t.Protocol, "sol", "deactivate")
	argv := []string{"ipmitool", "-I", "lanplus", "-H", t.Address, "-U", t.Username, "-E"}
	if t.Port > 0 && t.Port != 443 {
		argv = append(argv, "-p", strconv.Itoa(t.Port))
	}
	argv = append(argv, "sol", "activate")
	fc.WriteFrame(proto.FrameBinary, []byte("\r\n[PoskillRMM] Serial-over-LAN to "+t.Address+" (escape: ~.)\r\n"))
	return runPTYStream(fc, argv, []string{"IPMI_PASSWORD=" + t.Password}, t.Cols, t.Rows)
}
