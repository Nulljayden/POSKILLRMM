//go:build !no_virt

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

func init() {
	register("virt", map[string]rpcFunc{
		"virt.list":   func(ctx context.Context, a *Agent, p json.RawMessage) (any, error) { return listGuests(ctx), nil },
		"virt.action": virtAction,
	}, nil)
	guestsHook = func() []proto.Guest {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return listGuests(ctx)
	}
}

var macRe = regexp.MustCompile(`(?i)([0-9a-f]{2}(?::[0-9a-f]{2}){5})`)

func listGuests(ctx context.Context) []proto.Guest {
	var out []proto.Guest
	for _, rt := range []string{"docker", "podman"} {
		if !have(rt) {
			continue
		}
		o, err := run(ctx, rt, "ps", "-a", "--no-trunc", "--format", "{{json .}}")
		if err != nil {
			continue
		}
		for _, l := range lines(o) {
			var c map[string]any
			if json.Unmarshal([]byte(l), &c) != nil {
				continue
			}
			s := func(k string) string { v, _ := c[k].(string); return v }
			id := s("ID")
			if id == "" {
				id = s("Id")
			}
			name := s("Names")
			if name == "" {
				if ns, ok := c["Names"].([]any); ok && len(ns) > 0 {
					name, _ = ns[0].(string)
				}
			}
			state := s("State")
			if state == "" {
				state = s("Status")
			}
			out = append(out, proto.Guest{ID: id, Name: name, Type: rt, State: strings.ToLower(state), Image: s("Image")})
		}
	}
	if have("qm") { // Proxmox VE VMs
		if o, err := run(ctx, "qm", "list"); err == nil {
			for i, l := range lines(o) {
				f := strings.Fields(l)
				if i == 0 || len(f) < 3 {
					continue
				}
				g := proto.Guest{ID: f[0], Name: f[1], Type: "proxmox-qemu", State: f[2]}
				if cfg, err := run(ctx, "qm", "config", f[0]); err == nil {
					for _, cl := range lines(cfg) {
						if strings.HasPrefix(cl, "net") {
							if m := macRe.FindString(cl); m != "" {
								g.MACs = append(g.MACs, strings.ToLower(m))
							}
						}
						if strings.HasPrefix(cl, "smbios1:") {
							if i := strings.Index(cl, "uuid="); i > 0 {
								g.UUID = strings.ToLower(strings.Split(cl[i+5:], ",")[0])
							}
						}
					}
				}
				out = append(out, g)
			}
		}
	}
	if have("pct") { // Proxmox LXC
		if o, err := run(ctx, "pct", "list"); err == nil {
			for i, l := range lines(o) {
				f := strings.Fields(l)
				if i == 0 || len(f) < 3 {
					continue
				}
				g := proto.Guest{ID: f[0], Name: f[len(f)-1], Type: "proxmox-lxc", State: f[1]}
				if cfg, err := run(ctx, "pct", "config", f[0]); err == nil {
					for _, cl := range lines(cfg) {
						if strings.HasPrefix(cl, "net") {
							if m := macRe.FindString(cl); m != "" {
								g.MACs = append(g.MACs, strings.ToLower(m))
							}
						}
					}
				}
				out = append(out, g)
			}
		}
	} else if have("lxc-ls") {
		if o, err := run(ctx, "lxc-ls", "-f", "-F", "NAME,STATE"); err == nil {
			for i, l := range lines(o) {
				f := strings.Fields(l)
				if i > 0 && len(f) >= 2 {
					out = append(out, proto.Guest{ID: f[0], Name: f[0], Type: "lxc", State: strings.ToLower(f[1])})
				}
			}
		}
	}
	if have("virsh") && !have("qm") {
		if o, err := run(ctx, "virsh", "list", "--all"); err == nil {
			for _, l := range lines(o) {
				f := strings.Fields(l)
				if len(f) < 3 || f[0] == "Id" || strings.HasPrefix(f[0], "-") && len(f[0]) > 1 {
					continue
				}
				name := f[1]
				g := proto.Guest{ID: name, Name: name, Type: "libvirt", State: strings.Join(f[2:], " ")}
				if u, err := run(ctx, "virsh", "domuuid", name); err == nil {
					g.UUID = strings.ToLower(strings.TrimSpace(u))
				}
				if ifs, err := run(ctx, "virsh", "domiflist", name); err == nil {
					for _, m := range macRe.FindAllString(ifs, -1) {
						g.MACs = append(g.MACs, strings.ToLower(m))
					}
				}
				out = append(out, g)
			}
		}
	}
	if runtime.GOOS == "windows" {
		if o, err := runPS(ctx, `if (Get-Command Get-VM -ErrorAction SilentlyContinue) { Get-VM | ForEach-Object { [pscustomobject]@{id=$_.Id.Guid;name=$_.Name;state=[string]$_.State;macs=@($_ | Get-VMNetworkAdapter | ForEach-Object { $_.MacAddress })} } | ConvertTo-Json -Compress -Depth 3 }`); err == nil && strings.TrimSpace(o) != "" {
			if strings.HasPrefix(strings.TrimSpace(o), "{") {
				o = "[" + o + "]"
			}
			var rows []struct {
				ID, Name, State string
				Macs            []string
			}
			json.Unmarshal([]byte(o), &rows)
			for _, r := range rows {
				g := proto.Guest{ID: r.ID, Name: r.Name, Type: "hyperv", State: strings.ToLower(r.State), UUID: strings.ToLower(r.ID)}
				for _, m := range r.Macs {
					if len(m) == 12 {
						m = strings.ToLower(m[0:2] + ":" + m[2:4] + ":" + m[4:6] + ":" + m[6:8] + ":" + m[8:10] + ":" + m[10:12])
					}
					g.MACs = append(g.MACs, m)
				}
				out = append(out, g)
			}
		}
	}
	return out
}

var guestIDRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]+$`)

func virtAction(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct{ Type, ID, Action string }
	json.Unmarshal(raw, &p)
	if !guestIDRe.MatchString(p.ID) {
		return nil, errors.New("invalid guest id")
	}
	valid := map[string]bool{"start": true, "stop": true, "restart": true, "shutdown": true, "kill": true, "pause": true, "resume": true}
	if !valid[p.Action] {
		return nil, errors.New("invalid action")
	}
	var out string
	var err error
	switch p.Type {
	case "docker", "podman":
		act := map[string]string{"shutdown": "stop", "resume": "unpause", "pause": "pause"}[p.Action]
		if act == "" {
			act = p.Action
		}
		out, err = run(ctx, p.Type, act, p.ID)
	case "proxmox-qemu", "proxmox-lxc":
		bin := "qm"
		if p.Type == "proxmox-lxc" {
			bin = "pct"
		}
		act := map[string]string{"restart": "reboot", "kill": "stop", "pause": "suspend"}[p.Action]
		if act == "" {
			act = p.Action
		}
		out, err = run(ctx, bin, act, p.ID)
	case "libvirt":
		act := map[string]string{"stop": "shutdown", "restart": "reboot", "kill": "destroy", "pause": "suspend"}[p.Action]
		if act == "" {
			act = p.Action
		}
		out, err = run(ctx, "virsh", act, p.ID)
	case "lxc":
		act := map[string]string{"restart": "stop", "shutdown": "stop", "kill": "stop", "pause": "freeze", "resume": "unfreeze"}[p.Action]
		if act == "" {
			act = p.Action
		}
		out, err = run(ctx, "lxc-"+act, "-n", p.ID)
		if p.Action == "restart" && err == nil {
			out, err = run(ctx, "lxc-start", "-n", p.ID)
		}
	case "hyperv":
		cmd := map[string]string{"start": "Start-VM", "stop": "Stop-VM", "shutdown": "Stop-VM", "kill": "Stop-VM -TurnOff", "restart": "Restart-VM -Force", "pause": "Suspend-VM", "resume": "Resume-VM"}[p.Action]
		out, err = runPS(ctx, "Get-VM -Id "+psQuote(p.ID)+" | "+cmd+" -Confirm:$false")
	default:
		return nil, errors.New("unknown guest type")
	}
	return map[string]any{"ok": err == nil, "output": out}, err
}
