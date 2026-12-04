package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// Connector: runs on YOUR computer. For every web page saved in PoskillRMM
// that you can access, it listens on 127.0.0.1:<local port> and forwards
// connections through the RMM server to the device's agent, so
// http://127.0.0.1:<port> shows the device's local web UI from anywhere.

type ConnectorConfig struct {
	Server   string `json:"server"`
	APIToken string `json:"api_token"`
	Pin      string `json:"pin,omitempty"`
	Bind     string `json:"bind,omitempty"`
}

func ConnectorConfigPath() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "poskillrmm", "connector.json")
}

func LoadConnectorConfig() *ConnectorConfig {
	var c ConnectorConfig
	if b, err := os.ReadFile(ConnectorConfigPath()); err == nil {
		json.Unmarshal(b, &c)
	}
	return &c
}

func (c *ConnectorConfig) Save() error {
	os.MkdirAll(filepath.Dir(ConnectorConfigPath()), 0o700)
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(ConnectorConfigPath(), b, 0o600)
}

type webEntry struct {
	ID        int64  `json:"id"`
	DeviceID  string `json:"device_id"`
	Device    string `json:"device_name"`
	Name      string `json:"name"`
	Scheme    string `json:"scheme"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Path      string `json:"path"`
	LocalPort int    `json:"local_port"`
}

type listener struct {
	ln  net.Listener
	key string
}

func RunConnector(cfg *ConnectorConfig) error {
	if cfg.Bind == "" {
		cfg.Bind = "127.0.0.1"
	}
	a := New(&Config{Server: cfg.Server, CertPin: cfg.Pin})
	var mu sync.Mutex
	active := map[int]*listener{}
	first := true
	for {
		list, err := fetchWeb(a, cfg)
		if err != nil {
			log.Printf("could not load web pages: %v", err)
			if first {
				return err
			}
		} else {
			mu.Lock()
			want := map[int]bool{}
			changed := false
			for _, e := range list {
				want[e.LocalPort] = true
				key := fmt.Sprintf("%s|%s|%d", e.DeviceID, e.Host, e.Port)
				if l, ok := active[e.LocalPort]; ok && l.key == key {
					continue
				} else if ok {
					l.ln.Close()
				}
				ln, err := net.Listen("tcp", net.JoinHostPort(cfg.Bind, strconv.Itoa(e.LocalPort)))
				if err != nil {
					log.Printf("%s: cannot listen on port %d: %v", e.Name, e.LocalPort, err)
					continue
				}
				active[e.LocalPort] = &listener{ln: ln, key: key}
				changed = true
				go serveForward(a, cfg, ln, e)
			}
			for p, l := range active {
				if !want[p] {
					l.ln.Close()
					delete(active, p)
					changed = true
				}
			}
			mu.Unlock()
			if changed || first {
				printWeb(list, cfg.Bind, active)
			}
		}
		first = false
		time.Sleep(30 * time.Second)
	}
}

func fetchWeb(a *Agent, cfg *ConnectorConfig) ([]webEntry, error) {
	req, _ := http.NewRequest("GET", strings.TrimRight(cfg.Server, "/")+"/api/web-services", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.APIToken)
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var r struct {
		Services []webEntry `json:"services"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	return r.Services, nil
}

func printWeb(list []webEntry, bind string, active map[int]*listener) {
	sort.Slice(list, func(i, j int) bool { return list[i].LocalPort < list[j].LocalPort })
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "OPEN IN YOUR BROWSER\tWEB PAGE\tDEVICE\tTARGET (from the device)")
	for _, e := range list {
		if _, ok := active[e.LocalPort]; !ok {
			continue
		}
		fmt.Fprintf(tw, "%s://%s:%d%s\t%s\t%s\t%s:%d\n", e.Scheme, bind, e.LocalPort, e.Path, e.Name, e.Device, e.Host, e.Port)
	}
	tw.Flush()
	fmt.Println("\nKeep this window open. New web pages added in PoskillRMM appear automatically (checked every 30s).")
}

func serveForward(a *Agent, cfg *ConnectorConfig, ln net.Listener, e webEntry) {
	u := a.wsURL("/api/devices/" + url.PathEscape(e.DeviceID) + "/tunnel?host=" + url.QueryEscape(e.Host) + "&port=" + strconv.Itoa(e.Port))
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go forwardConn(a, c, u, cfg.APIToken)
	}
}

// forwardConn pipes a local TCP connection through a tunnel WebSocket.
func forwardConn(a *Agent, c net.Conn, wsURL, apiToken string) {
	defer c.Close()
	h := http.Header{}
	h.Set("Authorization", "Bearer "+apiToken)
	ws, resp, err := a.dialer.Dial(wsURL, h)
	if err != nil {
		if resp != nil {
			err = fmt.Errorf("%v (%s)", err, resp.Status)
		}
		log.Printf("tunnel: %v", err)
		return
	}
	nc := proto.NewNetConn(proto.NewWSFrameConn(ws))
	defer nc.Close()
	done := make(chan struct{}, 2)
	go func() { io.Copy(nc, c); done <- struct{}{} }()
	go func() {
		if _, err := io.Copy(c, nc); err != nil && !strings.Contains(err.Error(), "close") {
			log.Printf("tunnel: %v", err)
		}
		done <- struct{}{}
	}()
	<-done
}
