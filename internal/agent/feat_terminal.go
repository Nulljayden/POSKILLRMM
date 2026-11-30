//go:build !no_terminal

package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

func init() {
	register("terminal", map[string]rpcFunc{
		"terminal.shells": func(ctx context.Context, a *Agent, p json.RawMessage) (any, error) { return availableShells(), nil },
	}, map[string]streamFunc{
		"terminal": streamTerminal,
	})
}

func availableShells() []string {
	var out []string
	cands := []string{"bash", "zsh", "sh", "fish", "ash"}
	if runtime.GOOS == "windows" {
		cands = []string{"powershell.exe", "pwsh.exe", "cmd.exe"}
	}
	for _, c := range cands {
		if _, err := exec.LookPath(c); err == nil {
			out = append(out, c)
		}
	}
	return out
}

func defaultShell() []string {
	if runtime.GOOS == "windows" {
		if have("pwsh.exe") {
			return []string{"pwsh.exe", "-NoLogo"}
		}
		return []string{"powershell.exe", "-NoLogo"}
	}
	if s := os.Getenv("SHELL"); s != "" {
		return []string{s, "-l"}
	}
	for _, s := range []string{"/bin/bash", "/bin/zsh", "/bin/sh"} {
		if _, err := os.Stat(s); err == nil {
			return []string{s, "-l"}
		}
	}
	return []string{"/bin/sh"}
}

type termParams struct {
	Cols  int    `json:"cols"`
	Rows  int    `json:"rows"`
	Shell string `json:"shell"`
}

func streamTerminal(ctx context.Context, a *Agent, raw json.RawMessage, fc proto.FrameConn) error {
	var p termParams
	json.Unmarshal(raw, &p)
	argv := defaultShell()
	if p.Shell != "" {
		if path, err := exec.LookPath(p.Shell); err == nil {
			argv = []string{path}
			if runtime.GOOS != "windows" {
				argv = append(argv, "-l")
			}
		}
	}
	return runPTYStream(fc, argv, nil, p.Cols, p.Rows)
}
