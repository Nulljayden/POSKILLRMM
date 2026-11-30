//go:build !no_backstage

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// Backstage: background tools that never disturb a logged-in user.
func init() {
	register("backstage", map[string]rpcFunc{
		"proc.list":    procList,
		"proc.kill":    procKill,
		"svc.list":     svcList,
		"svc.action":   svcAction,
		"logs.read":    logsRead,
		"logs.sources": logsSources,
		"net.conns":    netConns,
		"sessions":     sessionsList,
		"sys.power":    sysPower,
	}, nil)
}

type procInfo struct {
	PID     int32   `json:"pid"`
	PPID    int32   `json:"ppid"`
	Name    string  `json:"name"`
	User    string  `json:"user"`
	CPU     float64 `json:"cpu"`
	Mem     float32 `json:"mem"`
	RSS     uint64  `json:"rss"`
	Cmd     string  `json:"cmd"`
	Status  string  `json:"status"`
	Started int64   `json:"started"`
}

func procList(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	ps, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, err
	}
	// sample CPU over a short window
	for _, p := range ps {
		p.PercentWithContext(ctx, 0)
	}
	time.Sleep(500 * time.Millisecond)
	out := make([]procInfo, 0, len(ps))
	for _, p := range ps {
		pi := procInfo{PID: p.Pid}
		pi.PPID, _ = p.Ppid()
		pi.Name, _ = p.Name()
		pi.User, _ = p.Username()
		pi.CPU, _ = p.PercentWithContext(ctx, 0)
		pi.Mem, _ = p.MemoryPercent()
		if mi, err := p.MemoryInfo(); err == nil && mi != nil {
			pi.RSS = mi.RSS
		}
		pi.Cmd, _ = p.Cmdline()
		if len(pi.Cmd) > 500 {
			pi.Cmd = pi.Cmd[:500]
		}
		if st, err := p.Status(); err == nil && len(st) > 0 {
			pi.Status = st[0]
		}
		if ct, err := p.CreateTime(); err == nil {
			pi.Started = ct / 1000
		}
		out = append(out, pi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CPU > out[j].CPU })
	return out, nil
}

func procKill(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct {
		PID   int32 `json:"pid"`
		Force bool  `json:"force"`
		Tree  bool  `json:"tree"`
	}
	json.Unmarshal(raw, &p)
	if p.PID <= 1 || int(p.PID) == os.Getpid() {
		return nil, errors.New("refusing to kill that process")
	}
	pr, err := process.NewProcess(p.PID)
	if err != nil {
		return nil, err
	}
	var kill func(*process.Process) error
	kill = func(x *process.Process) error {
		if p.Tree {
			if ch, err := x.Children(); err == nil {
				for _, c := range ch {
					kill(c)
				}
			}
		}
		if p.Force || runtime.GOOS == "windows" {
			return x.Kill()
		}
		return x.Terminate()
	}
	return map[string]bool{"ok": true}, kill(pr)
}

type svcInfo struct {
	Name        string `json:"name"`
	Display     string `json:"display"`
	State       string `json:"state"`
	Sub         string `json:"sub,omitempty"`
	Startup     string `json:"startup"`
	Description string `json:"description,omitempty"`
}

func svcList(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	switch runtime.GOOS {
	case "windows":
		out, err := runPS(ctx, `Get-CimInstance Win32_Service | Select-Object Name,DisplayName,State,StartMode,Description | ConvertTo-Json -Compress`)
		if err != nil {
			return nil, err
		}
		var rows []struct{ Name, DisplayName, State, StartMode, Description string }
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			return nil, err
		}
		res := make([]svcInfo, 0, len(rows))
		for _, r := range rows {
			res = append(res, svcInfo{Name: r.Name, Display: r.DisplayName, State: strings.ToLower(r.State), Startup: strings.ToLower(r.StartMode), Description: r.Description})
		}
		return res, nil
	case "darwin":
		out, err := run(ctx, "launchctl", "list")
		if err != nil {
			return nil, err
		}
		var res []svcInfo
		for i, l := range strings.Split(out, "\n") {
			f := strings.Fields(l)
			if i == 0 || len(f) < 3 {
				continue
			}
			st := "stopped"
			if f[0] != "-" {
				st = "running"
			}
			res = append(res, svcInfo{Name: f[2], Display: f[2], State: st, Sub: "exit " + f[1]})
		}
		return res, nil
	default:
		if have("systemctl") {
			units, err := run(ctx, "systemctl", "list-units", "--type=service", "--all", "--no-legend", "--plain", "--no-pager")
			if err != nil {
				return nil, err
			}
			files, _ := run(ctx, "systemctl", "list-unit-files", "--type=service", "--no-legend", "--plain", "--no-pager")
			startup := map[string]string{}
			for _, l := range strings.Split(files, "\n") {
				f := strings.Fields(l)
				if len(f) >= 2 {
					startup[f[0]] = f[1]
				}
			}
			seen := map[string]bool{}
			var res []svcInfo
			for _, l := range strings.Split(units, "\n") {
				f := strings.Fields(l)
				if len(f) < 4 {
					continue
				}
				seen[f[0]] = true
				res = append(res, svcInfo{Name: f[0], Display: strings.TrimSuffix(f[0], ".service"), State: f[2], Sub: f[3], Startup: startup[f[0]], Description: strings.Join(f[4:], " ")})
			}
			for n, s := range startup {
				if !seen[n] && !strings.Contains(n, "@") {
					res = append(res, svcInfo{Name: n, Display: strings.TrimSuffix(n, ".service"), State: "inactive", Sub: "dead", Startup: s})
				}
			}
			sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })
			return res, nil
		}
		if have("rc-status") {
			out, err := run(ctx, "rc-status", "-a")
			if err != nil {
				return nil, err
			}
			var res []svcInfo
			re := regexp.MustCompile(`^\s*(\S+)\s+\[\s*(\w+)\s*\]`)
			for _, l := range strings.Split(out, "\n") {
				if m := re.FindStringSubmatch(l); m != nil {
					res = append(res, svcInfo{Name: m[1], Display: m[1], State: m[2]})
				}
			}
			return res, nil
		}
		return nil, errors.New("no supported service manager (systemd / OpenRC) found")
	}
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9@._:\- ]+$`)

func svcAction(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct{ Name, Action string }
	json.Unmarshal(raw, &p)
	if !safeName.MatchString(p.Name) {
		return nil, errors.New("invalid service name")
	}
	valid := map[string]bool{"start": true, "stop": true, "restart": true, "enable": true, "disable": true}
	if !valid[p.Action] {
		return nil, errors.New("invalid action")
	}
	var out string
	var err error
	switch runtime.GOOS {
	case "windows":
		switch p.Action {
		case "start":
			out, err = runPS(ctx, "Start-Service -Name "+psQuote(p.Name))
		case "stop":
			out, err = runPS(ctx, "Stop-Service -Force -Name "+psQuote(p.Name))
		case "restart":
			out, err = runPS(ctx, "Restart-Service -Force -Name "+psQuote(p.Name))
		case "enable":
			out, err = runPS(ctx, "Set-Service -StartupType Automatic -Name "+psQuote(p.Name))
		case "disable":
			out, err = runPS(ctx, "Set-Service -StartupType Disabled -Name "+psQuote(p.Name))
		}
	case "darwin":
		m := map[string]string{"start": "kickstart", "stop": "kill", "restart": "kickstart", "enable": "enable", "disable": "disable"}
		args := []string{m[p.Action]}
		if p.Action == "restart" {
			args = append(args, "-k")
		}
		if p.Action == "stop" {
			args = append(args, "SIGTERM")
		}
		args = append(args, "system/"+p.Name)
		out, err = run(ctx, "launchctl", args...)
	default:
		if have("systemctl") {
			out, err = run(ctx, "systemctl", p.Action, p.Name)
		} else if p.Action == "enable" || p.Action == "disable" {
			verb := map[string]string{"enable": "add", "disable": "del"}[p.Action]
			out, err = run(ctx, "rc-update", verb, p.Name)
		} else {
			out, err = run(ctx, "rc-service", p.Name, p.Action)
		}
	}
	return map[string]any{"ok": err == nil, "output": out}, err
}

func logsSources(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	switch runtime.GOOS {
	case "windows":
		return []string{"System", "Application", "Security", "Setup"}, nil
	case "darwin":
		return []string{"system"}, nil
	default:
		if have("journalctl") {
			return []string{"journal"}, nil
		}
		var out []string
		for _, f := range []string{"/var/log/syslog", "/var/log/messages", "/var/log/auth.log", "/var/log/secure", "/var/log/kern.log", "/var/log/dmesg"} {
			if _, err := os.Stat(f); err == nil {
				out = append(out, f)
			}
		}
		return out, nil
	}
}

type logEntry struct {
	TS      int64  `json:"ts"`
	Level   string `json:"level"`
	Source  string `json:"source"`
	Message string `json:"message"`
}

func logsRead(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct {
		Source string `json:"source"`
		Lines  int    `json:"lines"`
		Unit   string `json:"unit"`
		Grep   string `json:"grep"`
		Level  string `json:"level"` // err, warning, info
	}
	json.Unmarshal(raw, &p)
	if p.Lines <= 0 || p.Lines > 5000 {
		p.Lines = 300
	}
	var res []logEntry
	switch runtime.GOOS {
	case "windows":
		src := p.Source
		if src == "" {
			src = "System"
		}
		filter := "@{LogName=" + psQuote(src)
		if lv := map[string]string{"err": "1,2", "warning": "1,2,3"}[p.Level]; lv != "" {
			filter += "; Level=" + lv
		}
		filter += "}"
		out, err := runPS(ctx, fmt.Sprintf(`Get-WinEvent -FilterHashtable %s -MaxEvents %d -ErrorAction SilentlyContinue | Select-Object @{n='ts';e={[int64](($_.TimeCreated.ToUniversalTime()-[datetime]'1970-01-01').TotalSeconds)}},LevelDisplayName,ProviderName,Message | ConvertTo-Json -Compress`, filter, p.Lines))
		if err != nil {
			return nil, err
		}
		var rows []struct {
			TS               int64 `json:"ts"`
			LevelDisplayName string
			ProviderName     string
			Message          string
		}
		if strings.HasPrefix(strings.TrimSpace(out), "{") {
			out = "[" + out + "]"
		}
		json.Unmarshal([]byte(out), &rows)
		for _, r := range rows {
			res = append(res, logEntry{r.TS, strings.ToLower(r.LevelDisplayName), r.ProviderName, r.Message})
		}
	case "darwin":
		args := []string{"show", "--last", "1h", "--style", "ndjson"}
		if p.Grep != "" {
			args = append(args, "--predicate", fmt.Sprintf("eventMessage CONTAINS[c] %q", p.Grep))
		}
		out, err := run(ctx, "log", args...)
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > p.Lines {
			lines = lines[len(lines)-p.Lines:]
		}
		for _, l := range lines {
			var e map[string]any
			if json.Unmarshal([]byte(l), &e) != nil {
				continue
			}
			s := func(k string) string { v, _ := e[k].(string); return v }
			t, _ := time.Parse("2006-01-02 15:04:05.000000-0700", s("timestamp"))
			res = append(res, logEntry{t.Unix(), s("messageType"), s("processImagePath"), s("eventMessage")})
		}
	default:
		if p.Source == "" || p.Source == "journal" {
			if !have("journalctl") {
				return nil, errors.New("journalctl not available; choose a log file")
			}
			args := []string{"-n", strconv.Itoa(p.Lines), "-o", "json", "--no-pager"}
			if p.Unit != "" {
				args = append(args, "-u", p.Unit)
			}
			if p.Grep != "" {
				args = append(args, "-g", p.Grep)
			}
			if p.Level != "" {
				args = append(args, "-p", p.Level)
			}
			out, err := run(ctx, "journalctl", args...)
			if err != nil && out == "" {
				return nil, err
			}
			prio := []string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}
			for _, l := range strings.Split(out, "\n") {
				var e map[string]any
				if json.Unmarshal([]byte(l), &e) != nil {
					continue
				}
				s := func(k string) string { v, _ := e[k].(string); return v }
				ts, _ := strconv.ParseInt(s("__REALTIME_TIMESTAMP"), 10, 64)
				lv := s("PRIORITY")
				if n, err := strconv.Atoi(lv); err == nil && n < len(prio) {
					lv = prio[n]
				}
				src := s("SYSLOG_IDENTIFIER")
				if src == "" {
					src = s("_COMM")
				}
				msg := s("MESSAGE")
				if msg == "" {
					if arr, ok := e["MESSAGE"].([]any); ok {
						b := make([]byte, 0, len(arr))
						for _, x := range arr {
							if f, ok := x.(float64); ok {
								b = append(b, byte(f))
							}
						}
						msg = string(b)
					}
				}
				res = append(res, logEntry{ts / 1e6, lv, src, msg})
			}
		} else {
			ok := false
			allowed, _ := logsSources(ctx, a, nil)
			for _, s := range allowed.([]string) {
				if s == p.Source {
					ok = true
				}
			}
			if !ok {
				return nil, errors.New("unknown log source")
			}
			f, err := os.Open(p.Source)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			st, _ := f.Stat()
			if st.Size() > 4<<20 {
				f.Seek(-4<<20, 2)
			}
			var lines []string
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 1<<20), 1<<20)
			for sc.Scan() {
				l := sc.Text()
				if p.Grep != "" && !strings.Contains(strings.ToLower(l), strings.ToLower(p.Grep)) {
					continue
				}
				lines = append(lines, l)
			}
			if len(lines) > p.Lines {
				lines = lines[len(lines)-p.Lines:]
			}
			for _, l := range lines {
				res = append(res, logEntry{Source: p.Source, Message: l})
			}
		}
	}
	return res, nil
}

func netConns(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	cs, err := net.ConnectionsWithContext(ctx, "inet")
	if err != nil {
		return nil, err
	}
	names := map[int32]string{}
	type conn struct {
		Proto  string `json:"proto"`
		Local  string `json:"local"`
		Remote string `json:"remote"`
		Status string `json:"status"`
		PID    int32  `json:"pid"`
		Proc   string `json:"proc"`
	}
	out := make([]conn, 0, len(cs))
	for _, c := range cs {
		pr := "tcp"
		if c.Type == 2 {
			pr = "udp"
		}
		if c.Family == 10 || c.Family == 23 {
			pr += "6"
		}
		n, ok := names[c.Pid]
		if !ok && c.Pid > 0 {
			if p, err := process.NewProcess(c.Pid); err == nil {
				n, _ = p.Name()
			}
			names[c.Pid] = n
		}
		r := ""
		if c.Raddr.IP != "" {
			r = fmt.Sprintf("%s:%d", c.Raddr.IP, c.Raddr.Port)
		}
		out = append(out, conn{pr, fmt.Sprintf("%s:%d", c.Laddr.IP, c.Laddr.Port), r, c.Status, c.Pid, n})
	}
	return out, nil
}

func sessionsList(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	us, err := host.Users()
	if err != nil {
		return nil, err
	}
	return us, nil
}

func sysPower(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct {
		Action string `json:"action"` // reboot | shutdown
		Delay  int    `json:"delay"`  // seconds
	}
	json.Unmarshal(raw, &p)
	if p.Action != "reboot" && p.Action != "shutdown" {
		return nil, errors.New("action must be reboot or shutdown")
	}
	go func() {
		time.Sleep(2 * time.Second)
		c := context.Background()
		switch runtime.GOOS {
		case "windows":
			flag := "/r"
			if p.Action == "shutdown" {
				flag = "/s"
			}
			run(c, "shutdown.exe", flag, "/t", strconv.Itoa(p.Delay), "/c", "PoskillRMM")
		default:
			mins := "now"
			if p.Delay > 0 {
				mins = "+" + strconv.Itoa((p.Delay+59)/60)
			}
			flag := "-r"
			if p.Action == "shutdown" {
				flag = "-h"
			}
			run(c, "shutdown", flag, mins)
		}
	}()
	return map[string]bool{"ok": true}, nil
}
