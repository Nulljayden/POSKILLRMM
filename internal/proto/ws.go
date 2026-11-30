package proto

import (
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// WSFrameConn adapts a gorilla WebSocket to FrameConn (safe for one reader + many writers).
type WSFrameConn struct {
	C  *websocket.Conn
	mu sync.Mutex
}

func NewWSFrameConn(c *websocket.Conn) *WSFrameConn {
	c.SetReadLimit(maxFrame)
	return &WSFrameConn{C: c}
}

func (w *WSFrameConn) ReadFrame() (int, []byte, error) {
	return w.C.ReadMessage()
}

func (w *WSFrameConn) WriteFrame(typ int, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.C.SetWriteDeadline(time.Now().Add(60 * time.Second))
	return w.C.WriteMessage(typ, data)
}

func (w *WSFrameConn) Close() error {
	w.mu.Lock()
	w.C.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	w.mu.Unlock()
	return w.C.Close()
}

// Pipe copies frames both ways until either side closes.
func Pipe(a, b FrameConn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src FrameConn) {
		for {
			t, d, err := src.ReadFrame()
			if err != nil {
				break
			}
			if err := dst.WriteFrame(t, d); err != nil {
				break
			}
		}
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	a.Close()
	b.Close()
}
