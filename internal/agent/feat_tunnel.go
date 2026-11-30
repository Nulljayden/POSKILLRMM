//go:build !no_tunnel

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// TCP tunnels let technicians reach SSH, RDP, VNC, SMB, web UIs etc. on the
// device (or on its LAN) without any inbound port forward: the browser / CLI
// connects to the server, the server relays to the agent's outbound stream.
func init() {
	register("tunnel", map[string]rpcFunc{
		"tunnel.check": tunnelCheck,
	}, map[string]streamFunc{
		"tunnel": streamTunnel,
	})
}

type tunnelParams struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

func (t *tunnelParams) addr() string {
	if t.Host == "" {
		t.Host = "127.0.0.1"
	}
	return net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
}

func tunnelCheck(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var ps struct {
		Host  string `json:"host"`
		Ports []int  `json:"ports"`
	}
	json.Unmarshal(raw, &ps)
	if len(ps.Ports) == 0 {
		ps.Ports = []int{22, 80, 443, 3389, 5900, 5901, 445, 8006, 9090}
	}
	res := map[string]any{}
	for _, p := range ps.Ports {
		tp := tunnelParams{ps.Host, p}
		start := time.Now()
		c, err := net.DialTimeout("tcp", tp.addr(), 2*time.Second)
		if err != nil {
			res[strconv.Itoa(p)] = map[string]any{"open": false}
			continue
		}
		c.Close()
		res[strconv.Itoa(p)] = map[string]any{"open": true, "ms": time.Since(start).Milliseconds()}
	}
	return res, nil
}

func streamTunnel(ctx context.Context, a *Agent, raw json.RawMessage, fc proto.FrameConn) error {
	var p tunnelParams
	json.Unmarshal(raw, &p)
	if p.Port <= 0 || p.Port > 65535 {
		return fmt.Errorf("invalid port")
	}
	c, err := net.DialTimeout("tcp", p.addr(), 10*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			t, d, err := fc.ReadFrame()
			if err != nil {
				c.Close()
				return
			}
			if t != proto.FrameBinary {
				continue
			}
			if _, err := c.Write(d); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			if werr := fc.WriteFrame(proto.FrameBinary, append([]byte(nil), buf[:n]...)); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	fc.Close()
	<-done
	return nil
}
