//go:build !no_update

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func init() {
	register("update", map[string]rpcFunc{
		"agent.update":    agentUpdate,
		"agent.restart":   agentRestart,
		"agent.uninstall": agentUninstall,
	}, nil)
}

func agentUpdate(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	json.Unmarshal(raw, &p)
	if p.URL == "" || p.SHA256 == "" {
		return nil, errors.New("url and sha256 required")
	}
	// Only accept a server-relative path: updates always come from our own server.
	if !strings.HasPrefix(p.URL, "/") || strings.HasPrefix(p.URL, "//") {
		return nil, errors.New("update URL must be a server path")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, _ := newReq(cctx, "GET", a.baseURL()+p.URL)
	req.Header = a.authHeader()
	resp, err := a.streamHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("download: %s", resp.Status)
	}
	tmp := exe + ".new"
	if runtime.GOOS == "windows" {
		// keep an .exe extension so Windows can test-launch it
		tmp = strings.TrimSuffix(exe, ".exe") + ".new.exe"
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	f.Close()
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(p.SHA256) {
		os.Remove(tmp)
		return nil, errors.New("checksum mismatch, update aborted")
	}
	// Pre-flight: make sure the OS will actually run the new binary before
	// swapping it in. Windows Smart App Control / AppLocker / antivirus can
	// block unsigned executables; if so, keep running the current version.
	tctx, tcancel := context.WithTimeout(ctx, 30*time.Second)
	vout, verr := exec.CommandContext(tctx, tmp, "version").CombinedOutput()
	tcancel()
	if verr != nil || !strings.Contains(string(vout), ".") {
		os.Remove(tmp)
		hint := ""
		if runtime.GOOS == "windows" {
			hint = " — Windows blocked it (Smart App Control, Defender or AppLocker). Sign the agent (see README: code signing) or allow it; the current agent keeps running"
		}
		return nil, fmt.Errorf("new agent binary failed to start: %v %s%s", verr, strings.TrimSpace(string(vout)), hint)
	}
	if runtime.GOOS == "windows" {
		os.Remove(exe + ".old")
		if err := os.Rename(exe, exe+".old"); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		return nil, err
	}
	log.Printf("agent updated, restarting")
	go func() { time.Sleep(time.Second); os.Exit(1) }() // service manager restarts us
	return map[string]bool{"ok": true}, nil
}

func agentRestart(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	go func() { time.Sleep(time.Second); os.Exit(1) }()
	return map[string]bool{"ok": true}, nil
}

func agentUninstall(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	go func() {
		time.Sleep(time.Second)
		if err := Uninstall(true); err != nil {
			log.Printf("uninstall: %v", err)
		}
		os.Exit(0)
	}()
	return map[string]bool{"ok": true}, nil
}
