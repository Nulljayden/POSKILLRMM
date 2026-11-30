//go:build !no_software

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

func init() {
	register("software", map[string]rpcFunc{
		"sw.managers": func(ctx context.Context, a *Agent, p json.RawMessage) (any, error) { return detectManagers(), nil },
		"sw.list":     swList,
		"sw.updates":  swUpdates,
		"sw.action":   swAction,
		"sw.search":   swSearch,
	}, nil)
	pkgManagersHook = detectManagers
}

type pkg struct {
	Name      string `json:"name"`
	ID        string `json:"id,omitempty"`
	Version   string `json:"version"`
	Available string `json:"available,omitempty"`
	Manager   string `json:"manager"`
	Publisher string `json:"publisher,omitempty"`
}

type manager struct {
	name      string
	bin       string
	installed func(ctx context.Context) ([]pkg, error)
	updates   func(ctx context.Context) ([]pkg, error)
	install   func(ctx context.Context, names []string) (string, error)
	remove    func(ctx context.Context, names []string) (string, error)
	upgrade   func(ctx context.Context, names []string) (string, error) // empty names = all
	search    func(ctx context.Context, q string) ([]pkg, error)
}

var pkgNameRe = regexp.MustCompile(`^[A-Za-z0-9._+:@/\-]+$`)

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func cmdArgs(prefix []string, names []string) []string {
	return append(append([]string{}, prefix...), names...)
}

// ---- Linux managers ----

func rpmInstalled(mgr string) func(ctx context.Context) ([]pkg, error) {
	return func(ctx context.Context) ([]pkg, error) {
		out, err := run(ctx, "rpm", "-qa", "--qf", `%{NAME}\t%{VERSION}-%{RELEASE}\t%{VENDOR}\n`)
		if err != nil {
			return nil, err
		}
		var res []pkg
		for _, l := range lines(out) {
			f := strings.Split(l, "\t")
			if len(f) >= 2 {
				p := pkg{Name: f[0], Version: f[1], Manager: mgr}
				if len(f) > 2 && f[2] != "(none)" {
					p.Publisher = f[2]
				}
				res = append(res, p)
			}
		}
		return res, nil
	}
}

func dnfLike(name string) *manager {
	return &manager{
		name: name, bin: name,
		installed: rpmInstalled(name),
		updates: func(ctx context.Context) ([]pkg, error) {
			out, _ := run(ctx, name, "-q", "check-update") // exit 100 when updates exist
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Fields(l)
				if len(f) != 3 || strings.HasPrefix(l, " ") || strings.Contains(l, "Obsoleting") {
					continue
				}
				n := f[0]
				if i := strings.LastIndex(n, "."); i > 0 {
					n = n[:i]
				}
				res = append(res, pkg{Name: n, Available: f[1], Manager: name})
			}
			return res, nil
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, name, cmdArgs([]string{"install", "-y"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, name, cmdArgs([]string{"remove", "-y"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, name, cmdArgs([]string{"upgrade", "-y"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, name, "-q", "search", q)
			var res []pkg
			for _, l := range lines(out) {
				if i := strings.Index(l, " : "); i > 0 && !strings.HasPrefix(l, "=") {
					n := strings.TrimSpace(l[:i])
					if j := strings.LastIndex(n, "."); j > 0 {
						n = n[:j]
					}
					res = append(res, pkg{Name: n, Publisher: strings.TrimSpace(l[i+3:]), Manager: name})
				}
			}
			return res, err
		},
	}
}

var linuxManagers = []*manager{
	{
		name: "apt", bin: "apt-get",
		installed: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "dpkg-query", "-W", "-f", `${db:Status-Abbrev}\t${Package}\t${Version}\t${Maintainer}\n`)
			if err != nil {
				return nil, err
			}
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "\t")
				if len(f) >= 3 && strings.HasPrefix(f[0], "ii") {
					p := pkg{Name: f[1], Version: f[2], Manager: "apt"}
					if len(f) > 3 {
						p.Publisher = f[3]
					}
					res = append(res, p)
				}
			}
			return res, nil
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			run(ctx, "apt-get", "update", "-qq")
			out, err := run(ctx, "apt", "list", "--upgradable")
			var res []pkg
			re := regexp.MustCompile(`^([^/]+)/\S+\s+(\S+)\s+\S+\s+\[upgradable from: ([^\]]+)\]`)
			for _, l := range lines(out) {
				if m := re.FindStringSubmatch(l); m != nil {
					res = append(res, pkg{Name: m[1], Available: m[2], Version: m[3], Manager: "apt"})
				}
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "apt-get", cmdArgs([]string{"install", "-y", "-o", "Dpkg::Options::=--force-confold"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "apt-get", cmdArgs([]string{"remove", "-y"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			if len(n) == 0 {
				run(ctx, "apt-get", "update", "-qq")
				return run(ctx, "apt-get", "full-upgrade", "-y", "-o", "Dpkg::Options::=--force-confold")
			}
			return run(ctx, "apt-get", cmdArgs([]string{"install", "--only-upgrade", "-y", "-o", "Dpkg::Options::=--force-confold"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, "apt-cache", "search", q)
			var res []pkg
			for _, l := range lines(out) {
				if i := strings.Index(l, " - "); i > 0 {
					res = append(res, pkg{Name: l[:i], Publisher: l[i+3:], Manager: "apt"})
				}
			}
			return res, err
		},
	},
	dnfLike("dnf"),
	dnfLike("yum"),
	{
		name: "zypper", bin: "zypper",
		installed: rpmInstalled("zypper"),
		updates: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "zypper", "-q", "-n", "lu")
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "|")
				if len(f) >= 5 && strings.TrimSpace(f[0]) == "v" {
					res = append(res, pkg{Name: strings.TrimSpace(f[2]), Version: strings.TrimSpace(f[3]), Available: strings.TrimSpace(f[4]), Manager: "zypper"})
				}
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "zypper", cmdArgs([]string{"-n", "in"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "zypper", cmdArgs([]string{"-n", "rm"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "zypper", cmdArgs([]string{"-n", "up"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, "zypper", "-q", "-n", "se", q)
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "|")
				if len(f) >= 3 && !strings.Contains(f[1], "Name") {
					res = append(res, pkg{Name: strings.TrimSpace(f[1]), Publisher: strings.TrimSpace(f[2]), Manager: "zypper"})
				}
			}
			return res, err
		},
	},
	{
		name: "apk", bin: "apk",
		installed: func(ctx context.Context) ([]pkg, error) { return apkList(ctx, "-I") },
		updates:   func(ctx context.Context) ([]pkg, error) { run(ctx, "apk", "update", "-q"); return apkList(ctx, "-u") },
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "apk", cmdArgs([]string{"add"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "apk", cmdArgs([]string{"del"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "apk", cmdArgs([]string{"upgrade"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, "apk", "search", "-v", q)
			var res []pkg
			for _, l := range lines(out) {
				n, v := splitApk(strings.Fields(l)[0])
				res = append(res, pkg{Name: n, Version: v, Manager: "apk"})
			}
			return res, err
		},
	},
	{
		name: "pacman", bin: "pacman",
		installed: func(ctx context.Context) ([]pkg, error) { return twoCol(ctx, "pacman", "pacman", "-Q") },
		updates: func(ctx context.Context) ([]pkg, error) {
			run(ctx, "pacman", "-Sy")
			out, err := run(ctx, "pacman", "-Qu")
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Fields(l) // name old -> new
				if len(f) >= 4 {
					res = append(res, pkg{Name: f[0], Version: f[1], Available: f[3], Manager: "pacman"})
				}
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "pacman", cmdArgs([]string{"-S", "--noconfirm", "--needed"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "pacman", cmdArgs([]string{"-R", "--noconfirm"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			if len(n) == 0 {
				return run(ctx, "pacman", "-Syu", "--noconfirm")
			}
			return run(ctx, "pacman", cmdArgs([]string{"-S", "--noconfirm"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, "pacman", "-Ss", q)
			var res []pkg
			for _, l := range lines(out) {
				if !strings.HasPrefix(l, " ") {
					f := strings.Fields(l)
					if len(f) >= 2 {
						n := f[0]
						if i := strings.Index(n, "/"); i >= 0 {
							n = n[i+1:]
						}
						res = append(res, pkg{Name: n, Version: f[1], Manager: "pacman"})
					}
				}
			}
			return res, err
		},
	},
	{
		name: "snap", bin: "snap",
		installed: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "snap", "list")
			var res []pkg
			for i, l := range lines(out) {
				f := strings.Fields(l)
				if i > 0 && len(f) >= 2 {
					p := pkg{Name: f[0], Version: f[1], Manager: "snap"}
					if len(f) >= 5 {
						p.Publisher = f[4]
					}
					res = append(res, p)
				}
			}
			return res, err
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			out, _ := run(ctx, "snap", "refresh", "--list")
			var res []pkg
			for i, l := range lines(out) {
				f := strings.Fields(l)
				if i > 0 && len(f) >= 2 && !strings.Contains(l, "All snaps up to date") {
					res = append(res, pkg{Name: f[0], Available: f[1], Manager: "snap"})
				}
			}
			return res, nil
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "snap", cmdArgs([]string{"install"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "snap", cmdArgs([]string{"remove"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "snap", cmdArgs([]string{"refresh"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, "snap", "find", q)
			var res []pkg
			for i, l := range lines(out) {
				f := strings.Fields(l)
				if i > 0 && len(f) >= 3 {
					res = append(res, pkg{Name: f[0], Version: f[1], Publisher: f[2], Manager: "snap"})
				}
			}
			return res, err
		},
	},
	{
		name: "flatpak", bin: "flatpak",
		installed: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "flatpak", "list", "--app", "--columns=application,version,origin")
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "\t")
				p := pkg{Name: f[0], Manager: "flatpak"}
				if len(f) > 1 {
					p.Version = f[1]
				}
				res = append(res, p)
			}
			return res, err
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "flatpak", "remote-ls", "--updates", "--app", "--columns=application,version")
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "\t")
				p := pkg{Name: f[0], Manager: "flatpak"}
				if len(f) > 1 {
					p.Available = f[1]
				}
				res = append(res, p)
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "flatpak", cmdArgs([]string{"install", "-y", "--noninteractive", "flathub"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "flatpak", cmdArgs([]string{"uninstall", "-y", "--noninteractive"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "flatpak", cmdArgs([]string{"update", "-y", "--noninteractive"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, "flatpak", "search", "--columns=application,version,name", q)
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "\t")
				if len(f) >= 3 {
					res = append(res, pkg{Name: f[0], Version: f[1], Publisher: f[2], Manager: "flatpak"})
				}
			}
			return res, err
		},
	},
}

func splitApk(s string) (string, string) {
	// name-1.2.3-r0 -> name, 1.2.3-r0
	parts := strings.Split(s, "-")
	if len(parts) < 3 {
		return s, ""
	}
	return strings.Join(parts[:len(parts)-2], "-"), strings.Join(parts[len(parts)-2:], "-")
}

func apkList(ctx context.Context, flag string) ([]pkg, error) {
	out, err := run(ctx, "apk", "list", flag)
	var res []pkg
	re := regexp.MustCompile(`upgradable from: ([^\]]+)`)
	for _, l := range lines(out) {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		n, v := splitApk(f[0])
		p := pkg{Name: n, Version: v, Manager: "apk"}
		if m := re.FindStringSubmatch(l); m != nil {
			_, old := splitApk(m[1])
			p.Available, p.Version = v, old
		}
		res = append(res, p)
	}
	return res, err
}

func twoCol(ctx context.Context, mgr, bin string, args ...string) ([]pkg, error) {
	out, err := run(ctx, bin, args...)
	var res []pkg
	for _, l := range lines(out) {
		f := strings.Fields(l)
		if len(f) >= 2 {
			res = append(res, pkg{Name: f[0], Version: f[1], Manager: mgr})
		}
	}
	return res, err
}

// ---- Windows ----

func wingetPath() string {
	if p, err := exec.LookPath("winget.exe"); err == nil {
		return p
	}
	// When running as SYSTEM winget is not on PATH.
	m, _ := filepath.Glob(filepath.Join(os.Getenv("ProgramFiles"), "WindowsApps", "Microsoft.DesktopAppInstaller_*_x64__8wekyb3d8bbwe", "winget.exe"))
	if len(m) == 0 {
		m, _ = filepath.Glob(filepath.Join(os.Getenv("ProgramFiles"), "WindowsApps", "Microsoft.DesktopAppInstaller_*__8wekyb3d8bbwe", "winget.exe"))
	}
	if len(m) > 0 {
		sort.Strings(m)
		return m[len(m)-1]
	}
	return ""
}

// parseWingetTable parses winget's fixed-width table output.
func parseWingetTable(out string) []pkg {
	ls := lines(out)
	hdr := -1
	for i, l := range ls {
		if strings.HasPrefix(strings.TrimSpace(l), "---") && i > 0 {
			hdr = i - 1
			break
		}
	}
	if hdr < 0 {
		return nil
	}
	h := ls[hdr]
	// strip progress spinner junk before header
	if i := strings.Index(h, "Name"); i > 0 {
		h = h[i:]
	}
	cols := []string{"Name", "Id", "Version", "Available", "Source"}
	pos := map[string]int{}
	for _, c := range cols {
		if i := strings.Index(h, c); i >= 0 {
			pos[c] = i
		}
	}
	get := func(l, c string) string {
		r := []rune(l)
		s, ok := pos[c]
		if !ok || s >= len(r) {
			return ""
		}
		e := len(r)
		for _, c2 := range cols {
			if p, ok := pos[c2]; ok && p > s && p < e {
				e = p
			}
		}
		if e > len(r) {
			e = len(r)
		}
		return strings.TrimSpace(string(r[s:e]))
	}
	var res []pkg
	for _, l := range ls[hdr+2:] {
		if strings.Contains(l, "upgrades available") || strings.Contains(l, "package(s) have") {
			continue
		}
		p := pkg{Name: get(l, "Name"), ID: get(l, "Id"), Version: get(l, "Version"), Available: get(l, "Available"), Manager: "winget"}
		if p.ID != "" {
			res = append(res, p)
		}
	}
	return res
}

var wingetCommon = []string{"--accept-source-agreements", "--disable-interactivity"}

var windowsManagers = []*manager{
	{
		name: "winget", bin: "winget.exe",
		installed: func(ctx context.Context) ([]pkg, error) {
			// registry is the authoritative list of installed programs
			out, err := runPS(ctx, `$k='HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'; Get-ItemProperty $k -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -and -not $_.SystemComponent } | Select-Object DisplayName,DisplayVersion,Publisher,PSChildName | Sort-Object DisplayName -Unique | ConvertTo-Json -Compress`)
			if err != nil {
				return nil, err
			}
			var rows []struct{ DisplayName, DisplayVersion, Publisher, PSChildName string }
			if strings.HasPrefix(strings.TrimSpace(out), "{") {
				out = "[" + out + "]"
			}
			json.Unmarshal([]byte(out), &rows)
			var res []pkg
			for _, r := range rows {
				res = append(res, pkg{Name: r.DisplayName, ID: r.PSChildName, Version: r.DisplayVersion, Publisher: r.Publisher, Manager: "winget"})
			}
			return res, nil
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, wingetPath(), append([]string{"upgrade", "--include-unknown"}, wingetCommon...)...)
			return parseWingetTable(out), ignoreWingetExit(err, out)
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return eachPkg(n, func(p string) (string, error) {
				return run(ctx, wingetPath(), append([]string{"install", "--id", p, "-e", "--silent", "--accept-package-agreements", "--scope", "machine"}, wingetCommon...)...)
			})
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return eachPkg(n, func(p string) (string, error) {
				return run(ctx, wingetPath(), append([]string{"uninstall", "--id", p, "-e", "--silent"}, wingetCommon...)...)
			})
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			if len(n) == 0 {
				return run(ctx, wingetPath(), append([]string{"upgrade", "--all", "--silent", "--include-unknown", "--accept-package-agreements"}, wingetCommon...)...)
			}
			return eachPkg(n, func(p string) (string, error) {
				return run(ctx, wingetPath(), append([]string{"upgrade", "--id", p, "-e", "--silent", "--accept-package-agreements"}, wingetCommon...)...)
			})
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := run(ctx, wingetPath(), append([]string{"search", q}, wingetCommon...)...)
			return parseWingetTable(out), ignoreWingetExit(err, out)
		},
	},
	{
		name: "choco", bin: "choco.exe",
		installed: func(ctx context.Context) ([]pkg, error) { return pipeList(ctx, "choco", "choco.exe", "list", "-r") },
		updates: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "choco.exe", "outdated", "-r")
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Split(l, "|")
				if len(f) >= 3 {
					res = append(res, pkg{Name: f[0], Version: f[1], Available: f[2], Manager: "choco"})
				}
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "choco.exe", cmdArgs([]string{"install", "-y", "--no-progress"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "choco.exe", cmdArgs([]string{"uninstall", "-y"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			if len(n) == 0 {
				n = []string{"all"}
			}
			return run(ctx, "choco.exe", cmdArgs([]string{"upgrade", "-y", "--no-progress"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			return pipeList(ctx, "choco", "choco.exe", "search", q, "-r")
		},
	},
	{
		name: "windowsupdate", bin: "powershell.exe",
		installed: func(ctx context.Context) ([]pkg, error) {
			out, err := runPS(ctx, `Get-HotFix | Select-Object HotFixID,Description,InstalledOn | ConvertTo-Json -Compress`)
			var rows []struct{ HotFixID, Description string }
			if strings.HasPrefix(strings.TrimSpace(out), "{") {
				out = "[" + out + "]"
			}
			json.Unmarshal([]byte(out), &rows)
			var res []pkg
			for _, r := range rows {
				res = append(res, pkg{Name: r.HotFixID, Publisher: r.Description, Manager: "windowsupdate"})
			}
			return res, err
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			out, err := runPS(ctx, `$s=New-Object -ComObject Microsoft.Update.Session; $r=$s.CreateUpdateSearcher().Search("IsInstalled=0 and IsHidden=0"); $r.Updates | ForEach-Object { [pscustomobject]@{n=$_.Title;id=$_.Identity.UpdateID} } | ConvertTo-Json -Compress`)
			if err != nil {
				return nil, err
			}
			var rows []struct{ N, ID string }
			if strings.HasPrefix(strings.TrimSpace(out), "{") {
				out = "[" + out + "]"
			}
			json.Unmarshal([]byte(out), &rows)
			var res []pkg
			for _, r := range rows {
				res = append(res, pkg{Name: r.N, ID: r.ID, Available: "pending", Manager: "windowsupdate"})
			}
			return res, nil
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return "", errors.New("use upgrade to install Windows updates")
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return "", errors.New("removing Windows updates is not supported")
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return runPS(ctx, `$s=New-Object -ComObject Microsoft.Update.Session; $r=$s.CreateUpdateSearcher().Search("IsInstalled=0 and IsHidden=0"); if($r.Updates.Count -eq 0){'No updates';exit}; $c=New-Object -ComObject Microsoft.Update.UpdateColl; $r.Updates | ForEach-Object { $_.AcceptEula(); [void]$c.Add($_) }; $d=$s.CreateUpdateDownloader(); $d.Updates=$c; [void]$d.Download(); $i=$s.CreateUpdateInstaller(); $i.Updates=$c; $res=$i.Install(); "Result: $($res.ResultCode) RebootRequired: $($res.RebootRequired)"`)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) { return nil, nil },
	},
}

func ignoreWingetExit(err error, out string) error {
	if err != nil && strings.Contains(out, "---") {
		return nil
	}
	return err
}

func eachPkg(names []string, f func(string) (string, error)) (string, error) {
	var b strings.Builder
	var last error
	for _, n := range names {
		o, err := f(n)
		b.WriteString(o)
		if err != nil {
			b.WriteString(err.Error() + "\n")
			last = err
		}
	}
	return b.String(), last
}

func pipeList(ctx context.Context, mgr, bin string, args ...string) ([]pkg, error) {
	out, err := run(ctx, bin, args...)
	var res []pkg
	for _, l := range lines(out) {
		f := strings.Split(l, "|")
		if len(f) >= 2 {
			res = append(res, pkg{Name: f[0], Version: f[1], Manager: mgr})
		}
	}
	return res, err
}

// ---- macOS ----

// brew refuses to run as root, so run it as the owner of the Homebrew prefix.
func brewRun(ctx context.Context, args ...string) (string, error) {
	bin := "/opt/homebrew/bin/brew"
	if _, err := os.Stat(bin); err != nil {
		bin = "/usr/local/bin/brew"
	}
	st, err := os.Stat(bin)
	if err != nil {
		return "", errors.New("homebrew not installed")
	}
	if os.Geteuid() == 0 {
		if uid, ok := fileOwnerUID(st); ok && uid != 0 {
			u := fmt.Sprint(uid)
			if out, err := run(ctx, "id", "-un", u); err == nil {
				u = strings.TrimSpace(out)
			}
			return runEnv(ctx, []string{"HOMEBREW_NO_AUTO_UPDATE=1"}, "sudo", append([]string{"-H", "-u", u, bin}, args...)...)
		}
	}
	return runEnv(ctx, []string{"HOMEBREW_NO_AUTO_UPDATE=1"}, bin, args...)
}

var darwinManagers = []*manager{
	{
		name: "softwareupdate", bin: "softwareupdate",
		installed: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "system_profiler", "SPApplicationsDataType", "-json")
			if err != nil {
				return nil, err
			}
			var r struct {
				Apps []struct {
					Name    string `json:"_name"`
					Version string `json:"version"`
					Info    string `json:"obtained_from"`
				} `json:"SPApplicationsDataType"`
			}
			json.Unmarshal([]byte(out), &r)
			var res []pkg
			for _, a := range r.Apps {
				res = append(res, pkg{Name: a.Name, Version: a.Version, Publisher: a.Info, Manager: "softwareupdate"})
			}
			return res, nil
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			out, err := run(ctx, "softwareupdate", "-l")
			var res []pkg
			for _, l := range lines(out) {
				if strings.Contains(l, "* Label:") {
					res = append(res, pkg{Name: strings.TrimSpace(strings.SplitN(l, "Label:", 2)[1]), Available: "pending", Manager: "softwareupdate"})
				}
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return run(ctx, "softwareupdate", cmdArgs([]string{"-i"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) { return "", errors.New("not supported") },
		upgrade: func(ctx context.Context, n []string) (string, error) {
			if len(n) == 0 {
				return run(ctx, "softwareupdate", "-i", "-a", "--agree-to-license")
			}
			return run(ctx, "softwareupdate", cmdArgs([]string{"-i", "--agree-to-license"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) { return nil, nil },
	},
	{
		name: "brew", bin: "brew",
		installed: func(ctx context.Context) ([]pkg, error) {
			out, err := brewRun(ctx, "list", "--versions")
			var res []pkg
			for _, l := range lines(out) {
				f := strings.Fields(l)
				if len(f) >= 2 {
					res = append(res, pkg{Name: f[0], Version: f[len(f)-1], Manager: "brew"})
				}
			}
			return res, err
		},
		updates: func(ctx context.Context) ([]pkg, error) {
			brewRun(ctx, "update")
			out, err := brewRun(ctx, "outdated", "--verbose")
			var res []pkg
			for _, l := range lines(out) {
				// name (1.0) < 1.1
				f := strings.Fields(l)
				if len(f) >= 4 {
					res = append(res, pkg{Name: f[0], Version: strings.Trim(f[1], "()"), Available: f[len(f)-1], Manager: "brew"})
				}
			}
			return res, err
		},
		install: func(ctx context.Context, n []string) (string, error) {
			return brewRun(ctx, cmdArgs([]string{"install"}, n)...)
		},
		remove: func(ctx context.Context, n []string) (string, error) {
			return brewRun(ctx, cmdArgs([]string{"uninstall"}, n)...)
		},
		upgrade: func(ctx context.Context, n []string) (string, error) {
			return brewRun(ctx, cmdArgs([]string{"upgrade"}, n)...)
		},
		search: func(ctx context.Context, q string) ([]pkg, error) {
			out, err := brewRun(ctx, "search", q)
			var res []pkg
			for _, l := range lines(out) {
				if !strings.HasPrefix(l, "==>") {
					res = append(res, pkg{Name: strings.TrimSpace(l), Manager: "brew"})
				}
			}
			return res, err
		},
	},
}

func allManagers() []*manager {
	switch runtime.GOOS {
	case "windows":
		return windowsManagers
	case "darwin":
		return darwinManagers
	default:
		return linuxManagers
	}
}

func detectManagers() []string {
	var out []string
	for _, m := range allManagers() {
		switch {
		case m.name == "winget":
			if wingetPath() != "" {
				out = append(out, m.name)
			}
		case m.name == "brew":
			if _, err := os.Stat("/opt/homebrew/bin/brew"); err == nil {
				out = append(out, m.name)
			} else if _, err := os.Stat("/usr/local/bin/brew"); err == nil {
				out = append(out, m.name)
			}
		case m.name == "yum" && have("dnf"):
			// prefer dnf
		default:
			if have(m.bin) {
				out = append(out, m.name)
			}
		}
	}
	return out
}

func getManager(name string) (*manager, error) {
	avail := detectManagers()
	if name == "" || name == "auto" {
		if len(avail) == 0 {
			return nil, errors.New("no supported package manager found")
		}
		name = avail[0]
	}
	for _, a := range avail {
		if a == name {
			for _, m := range allManagers() {
				if m.name == name {
					return m, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("package manager %q not available", name)
}

type swParams struct {
	Manager  string   `json:"manager"`
	Action   string   `json:"action"` // install | remove | upgrade | upgrade_all
	Packages []string `json:"packages"`
	Query    string   `json:"query"`
}

func swCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 2*time.Hour)
}

func swList(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p swParams
	json.Unmarshal(raw, &p)
	ms := []string{p.Manager}
	if p.Manager == "" || p.Manager == "all" {
		ms = detectManagers()
	}
	var res []pkg
	var errs []string
	for _, n := range ms {
		m, err := getManager(n)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		l, err := m.installed(ctx)
		if err != nil {
			errs = append(errs, n+": "+err.Error())
		}
		res = append(res, l...)
	}
	sort.Slice(res, func(i, j int) bool { return strings.ToLower(res[i].Name) < strings.ToLower(res[j].Name) })
	return map[string]any{"packages": res, "errors": errs, "managers": detectManagers()}, nil
}

func swUpdates(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p swParams
	json.Unmarshal(raw, &p)
	ms := []string{p.Manager}
	if p.Manager == "" || p.Manager == "all" {
		ms = detectManagers()
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var res []pkg
	var errs []string
	for _, n := range ms {
		m, err := getManager(n)
		if err != nil {
			continue
		}
		l, err := m.updates(cctx)
		if err != nil {
			errs = append(errs, n+": "+err.Error())
		}
		res = append(res, l...)
	}
	return map[string]any{"updates": res, "errors": errs}, nil
}

func swAction(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p swParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	for _, n := range p.Packages {
		if !pkgNameRe.MatchString(n) {
			return nil, fmt.Errorf("invalid package name %q", n)
		}
	}
	cctx, cancel := swCtx(ctx)
	defer cancel()
	if p.Action == "upgrade_all" && (p.Manager == "" || p.Manager == "all") {
		var b strings.Builder
		for _, n := range detectManagers() {
			m, _ := getManager(n)
			if m == nil {
				continue
			}
			o, err := m.upgrade(cctx, nil)
			fmt.Fprintf(&b, "== %s ==\n%s\n", n, o)
			if err != nil {
				fmt.Fprintf(&b, "error: %v\n", err)
			}
		}
		return map[string]any{"output": b.String()}, nil
	}
	m, err := getManager(p.Manager)
	if err != nil {
		return nil, err
	}
	var out string
	switch p.Action {
	case "install":
		if len(p.Packages) == 0 {
			return nil, errors.New("no packages given")
		}
		out, err = m.install(cctx, p.Packages)
	case "remove":
		if len(p.Packages) == 0 {
			return nil, errors.New("no packages given")
		}
		out, err = m.remove(cctx, p.Packages)
	case "upgrade":
		out, err = m.upgrade(cctx, p.Packages)
	case "upgrade_all":
		out, err = m.upgrade(cctx, nil)
	default:
		return nil, errors.New("unknown action")
	}
	if len(out) > 200000 {
		out = out[len(out)-200000:]
	}
	if err != nil {
		return map[string]any{"output": out, "error": err.Error()}, nil
	}
	return map[string]any{"output": out}, nil
}

func swSearch(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p swParams
	json.Unmarshal(raw, &p)
	if !pkgNameRe.MatchString(p.Query) {
		return nil, errors.New("invalid search query")
	}
	m, err := getManager(p.Manager)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := m.search(cctx, p.Query)
	if len(res) > 300 {
		res = res[:300]
	}
	return res, err
}
