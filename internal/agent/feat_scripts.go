//go:build !no_scripts

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func init() {
	register("scripts", map[string]rpcFunc{
		"script.run":       scriptRun,
		"script.languages": func(ctx context.Context, a *Agent, p json.RawMessage) (any, error) { return scriptLanguages(), nil },
	}, nil)
}

type interp struct {
	ext  string
	argv func(file string) []string
	bins []string
}

var interpreters = map[string]interp{
	"bash":   {".sh", func(f string) []string { return []string{"bash", f} }, []string{"bash"}},
	"sh":     {".sh", func(f string) []string { return []string{"sh", f} }, []string{"sh"}},
	"zsh":    {".zsh", func(f string) []string { return []string{"zsh", f} }, []string{"zsh"}},
	"python": {".py", func(f string) []string { return []string{pythonBin(), f} }, []string{"python3", "python"}},
	"powershell": {".ps1", func(f string) []string {
		return []string{psBin(), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", f}
	}, []string{"powershell.exe", "pwsh", "pwsh.exe"}},
	"cmd":  {".cmd", func(f string) []string { return []string{"cmd.exe", "/c", f} }, []string{"cmd.exe"}},
	"perl": {".pl", func(f string) []string { return []string{"perl", f} }, []string{"perl"}},
}

func pythonBin() string {
	if have("python3") {
		return "python3"
	}
	return "python"
}

func psBin() string {
	if runtime.GOOS == "windows" {
		return "powershell.exe"
	}
	return "pwsh"
}

func scriptLanguages() []string {
	var out []string
	for name, in := range interpreters {
		for _, b := range in.bins {
			if have(b) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

type scriptParams struct {
	Language string            `json:"language"`
	Content  string            `json:"content"`
	Timeout  int               `json:"timeout"` // seconds
	Args     []string          `json:"args"`
	Env      map[string]string `json:"env"`
}

type limitedBuf struct {
	b     bytes.Buffer
	limit int
	trunc bool
}

func (l *limitedBuf) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > l.limit {
		room := l.limit - l.b.Len()
		if room > 0 {
			l.b.Write(p[:room])
		}
		l.trunc = true
		return len(p), nil
	}
	return l.b.Write(p)
}

func (l *limitedBuf) String() string {
	s := l.b.String()
	if l.trunc {
		s += "\n...[output truncated]"
	}
	return s
}

func scriptRun(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p scriptParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	in, ok := interpreters[strings.ToLower(p.Language)]
	if !ok {
		return nil, fmt.Errorf("unknown script language %q", p.Language)
	}
	if p.Timeout <= 0 {
		p.Timeout = 300
	}
	dir, err := os.MkdirTemp("", "poskill-script-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	content := p.Content
	if in.ext == ".cmd" || in.ext == ".ps1" {
		content = strings.ReplaceAll(content, "\r\n", "\n")
		content = strings.ReplaceAll(content, "\n", "\r\n")
	}
	file := filepath.Join(dir, "script"+in.ext)
	if in.ext == ".ps1" {
		// BOM so Windows PowerShell 5 reads UTF-8 correctly
		content = "\xef\xbb\xbf" + content
	}
	if err := os.WriteFile(file, []byte(content), 0o700); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(context.Background(), time.Duration(p.Timeout)*time.Second)
	defer cancel()
	argv := append(in.argv(file), p.Args...)
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for k, v := range p.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	hideWindow(cmd)
	stdout, stderr := &limitedBuf{limit: 1 << 20}, &limitedBuf{limit: 1 << 20}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	start := time.Now()
	err = cmd.Run()
	res := map[string]any{
		"stdout":    stdout.String(),
		"stderr":    stderr.String(),
		"duration":  time.Since(start).Seconds(),
		"exit_code": 0,
	}
	if cmd.ProcessState != nil {
		res["exit_code"] = cmd.ProcessState.ExitCode()
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		res["timed_out"] = true
		res["exit_code"] = -1
	} else if err != nil && cmd.ProcessState == nil {
		return nil, err
	}
	return res, nil
}
