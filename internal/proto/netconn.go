package proto

import (
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
)

// NetConn adapts a FrameConn (binary frames) to net.Conn, so standard
// libraries (net/http reverse proxy, TCP forwarding) can run over agent streams.
type NetConn struct {
	fc     FrameConn
	buf    []byte
	mu     sync.Mutex
	closed bool
}

func NewNetConn(fc FrameConn) *NetConn { return &NetConn{fc: fc} }

func (c *NetConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.buf) == 0 {
		t, d, err := c.fc.ReadFrame()
		if err != nil {
			return 0, err
		}
		if t == FrameBinary {
			c.buf = d
			continue
		}
		// text frames carry control messages, e.g. {"error":"dial tcp ...: refused"}
		var m struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(d, &m) == nil && m.Error != "" {
			return 0, errors.New(m.Error)
		}
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *NetConn) Write(p []byte) (int, error) {
	for off := 0; off < len(p); off += 64 << 10 {
		end := off + 64<<10
		if end > len(p) {
			end = len(p)
		}
		if err := c.fc.WriteFrame(FrameBinary, append([]byte(nil), p[off:end]...)); err != nil {
			return off, err
		}
	}
	return len(p), nil
}

func (c *NetConn) Close() error                     { return c.fc.Close() }
func (c *NetConn) LocalAddr() net.Addr              { return dummyAddr{} }
func (c *NetConn) RemoteAddr() net.Addr             { return dummyAddr{} }
func (c *NetConn) SetDeadline(time.Time) error      { return nil }
func (c *NetConn) SetReadDeadline(time.Time) error  { return nil }
func (c *NetConn) SetWriteDeadline(time.Time) error { return nil }

type dummyAddr struct{}

func (dummyAddr) Network() string { return "rmm-agent" }
func (dummyAddr) String() string  { return "agent-tunnel" }
