package agent

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// TunnelClient forwards a local TCP port to host:port reachable from a device's
// agent, through the RMM server. Use it for RDP, SSH, SMB, VNC... with native clients.
func TunnelClient(server, apiToken, pin, device, target, listen string) error {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return fmt.Errorf("target must be host:port: %w", err)
	}
	a := New(&Config{Server: server, CertPin: pin})
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	log.Printf("forwarding %s -> device %s -> %s", l.Addr(), device, target)
	u := a.wsURL("/api/devices/" + url.PathEscape(device) + "/tunnel?host=" + url.QueryEscape(host) + "&port=" + url.QueryEscape(port))
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func(c net.Conn) {
			defer c.Close()
			h := http.Header{}
			h.Set("Authorization", "Bearer "+apiToken)
			ws, resp, err := a.dialer.Dial(u, h)
			if err != nil {
				if resp != nil {
					err = fmt.Errorf("%v (%s)", err, resp.Status)
				}
				log.Printf("tunnel: %v", err)
				return
			}
			fc := proto.NewWSFrameConn(ws)
			defer fc.Close()
			go func() {
				buf := make([]byte, 64<<10)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						if fc.WriteFrame(proto.FrameBinary, append([]byte(nil), buf[:n]...)) != nil {
							break
						}
					}
					if err != nil {
						break
					}
				}
				fc.Close()
			}()
			for {
				t, d, err := fc.ReadFrame()
				if err != nil {
					return
				}
				if t == proto.FrameText {
					if strings.Contains(string(d), "error") {
						log.Printf("tunnel: %s", d)
					}
					continue
				}
				if _, err := c.Write(d); err != nil {
					return
				}
			}
		}(c)
	}
}
