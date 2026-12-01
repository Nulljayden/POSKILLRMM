package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

// AgentConn is one live control channel (WebSocket or long-poll).
type AgentConn struct {
	DeviceID  string
	Transport string
	Features  []string
	out       chan proto.Msg
	done      chan struct{}
	closeOnce sync.Once
	lastSeen  atomic.Int64
	Connected time.Time
}

func (c *AgentConn) close() {
	c.closeOnce.Do(func() { close(c.done) })
}

func (c *AgentConn) send(m proto.Msg) error {
	select {
	case c.out <- m:
		return nil
	case <-c.done:
		return errors.New("agent disconnected")
	case <-time.After(10 * time.Second):
		return errors.New("agent send queue full")
	}
}

type streamWait struct {
	deviceID string
	ch       chan proto.FrameConn
}

// httpStream pairs the two halves of an HTTPS-streamed agent connection.
type httpStream struct {
	sid      string
	deviceID string
	down     http.ResponseWriter
	flusher  http.Flusher
	upBody   io.ReadCloser
	mu       sync.Mutex
	done     chan struct{}
	paired   chan struct{}
	once     sync.Once
}

func (h *httpStream) ReadFrame() (int, []byte, error) { return proto.ReadRawFrame(h.upBody) }
func (h *httpStream) WriteFrame(t int, d []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.done:
		return io.ErrClosedPipe
	default:
	}
	if err := proto.WriteRawFrame(h.down, t, d); err != nil {
		return err
	}
	h.flusher.Flush()
	return nil
}
func (h *httpStream) Close() error {
	h.once.Do(func() { close(h.done) })
	return nil
}

type Hub struct {
	s        *Server
	mu       sync.RWMutex
	conns    map[string]*AgentConn
	pending  sync.Map // rpc id -> chan proto.Msg
	streams  sync.Map // sid -> *streamWait
	hstreams sync.Map // sid -> *httpStream (waiting for up half)
	seq      atomic.Int64
}

func newHub(s *Server) *Hub {
	h := &Hub{s: s, conns: map[string]*AgentConn{}}
	go h.reaper()
	return h
}

func (h *Hub) Get(deviceID string) *AgentConn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.conns[deviceID]
}

func (h *Hub) Online(deviceID string) bool { return h.Get(deviceID) != nil }

func (h *Hub) register(c *AgentConn) {
	h.mu.Lock()
	old := h.conns[c.DeviceID]
	h.conns[c.DeviceID] = c
	h.mu.Unlock()
	if old != nil && old != c {
		old.close()
	}
	h.s.events.publish(Event{Type: "device.online", DeviceID: c.DeviceID, Data: map[string]any{"transport": c.Transport}})
}

func (h *Hub) unregister(c *AgentConn) {
	h.mu.Lock()
	cur := h.conns[c.DeviceID]
	if cur == c {
		delete(h.conns, c.DeviceID)
	}
	h.mu.Unlock()
	c.close()
	if cur == c {
		h.s.db.Exec(`UPDATE devices SET last_seen=? WHERE id=?`, now(), c.DeviceID)
		h.s.events.publish(Event{Type: "device.offline", DeviceID: c.DeviceID})
	}
}

// reaper drops long-poll agents that stopped polling.
func (h *Hub) reaper() {
	for range time.Tick(15 * time.Second) {
		h.mu.RLock()
		var dead []*AgentConn
		for _, c := range h.conns {
			if c.Transport == "https" && time.Now().Unix()-c.lastSeen.Load() > 75 {
				dead = append(dead, c)
			}
		}
		h.mu.RUnlock()
		for _, c := range dead {
			h.unregister(c)
		}
	}
}

// Call performs an RPC on a device agent.
func (h *Hub) Call(ctx context.Context, deviceID, method string, params any) (json.RawMessage, error) {
	c := h.Get(deviceID)
	if c == nil {
		return nil, errStatus(409, "device is offline")
	}
	id := strconv.FormatInt(h.seq.Add(1), 36)
	ch := make(chan proto.Msg, 1)
	h.pending.Store(id, ch)
	defer h.pending.Delete(id)
	var data json.RawMessage
	switch v := params.(type) {
	case nil:
		data = json.RawMessage("{}")
	case json.RawMessage:
		data = v
	default:
		data = proto.MustJSON(v)
	}
	if err := c.send(proto.Msg{Type: proto.TypeRPC, ID: id, Method: method, Data: data}); err != nil {
		return nil, errStatus(409, "%v", err)
	}
	select {
	case m := <-ch:
		if m.Error != "" {
			return nil, errStatus(502, "%s", m.Error)
		}
		return m.Data, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, errStatus(409, "device disconnected")
	}
}

// OpenStream asks the agent to dial back a stream and waits for it.
func (h *Hub) OpenStream(ctx context.Context, deviceID, kind string, params any) (proto.FrameConn, error) {
	sid := randToken(18)
	w := &streamWait{deviceID: deviceID, ch: make(chan proto.FrameConn, 1)}
	h.streams.Store(sid, w)
	defer h.streams.Delete(sid)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := h.Call(cctx, deviceID, "stream.open", proto.StreamOpen{SID: sid, Kind: kind, Params: proto.MustJSON(params)}); err != nil {
		return nil, err
	}
	select {
	case fc := <-w.ch:
		return fc, nil
	case <-cctx.Done():
		return nil, errStatus(504, "agent did not open the stream in time")
	}
}

func (h *Hub) deliverStream(sid, deviceID string, fc proto.FrameConn) bool {
	v, ok := h.streams.Load(sid)
	if !ok {
		return false
	}
	w := v.(*streamWait)
	if w.deviceID != deviceID {
		return false
	}
	select {
	case w.ch <- fc:
		return true
	default:
		return false
	}
}

// handleMsg processes an agent -> server message.
func (h *Hub) handleMsg(c *AgentConn, m proto.Msg) {
	c.lastSeen.Store(time.Now().Unix())
	switch m.Type {
	case proto.TypeResult:
		if v, ok := h.pending.Load(m.ID); ok {
			select {
			case v.(chan proto.Msg) <- m:
			default:
			}
		}
	case proto.TypeMetrics:
		var mt proto.Metrics
		if json.Unmarshal(m.Data, &mt) == nil {
			h.s.ingestMetrics(c.DeviceID, &mt)
		}
	case proto.TypeInventory:
		var inv proto.Inventory
		if json.Unmarshal(m.Data, &inv) == nil {
			h.s.updateInventory(c.DeviceID, &inv)
		}
	case proto.TypeEvent:
		h.s.events.publish(Event{Type: "agent." + m.Method, DeviceID: c.DeviceID, Data: m.Data})
	case proto.TypePong, proto.TypePing:
	default:
		log.Printf("agent %s: unknown message type %q", c.DeviceID, m.Type)
	}
}

// onHello registers an agent after it identified itself.
func (h *Hub) onHello(deviceID, transport string, raw json.RawMessage) (*AgentConn, error) {
	var hello proto.Hello
	if err := json.Unmarshal(raw, &hello); err != nil {
		return nil, err
	}
	c := &AgentConn{DeviceID: deviceID, Transport: transport, Features: hello.Features, out: make(chan proto.Msg, 256), done: make(chan struct{}), Connected: time.Now()}
	c.lastSeen.Store(time.Now().Unix())
	h.s.db.Exec(`UPDATE devices SET agent_version=?, features=?, local_disabled=?, transport=?, last_seen=? WHERE id=?`,
		hello.AgentVersion, jsonStr(hello.Features), jsonStr(hello.LocalDisabled), transport, now(), deviceID)
	h.s.updateInventory(deviceID, &hello.Inventory)
	pol := h.s.effectivePolicy(deviceID)
	c.out <- proto.Msg{Type: proto.TypeWelcome, Data: proto.MustJSON(pol)}
	h.register(c)
	go h.s.runQueuedJobs(deviceID)
	go h.s.runPendingApps(deviceID)
	return c, nil
}

// pushPolicy sends the current effective policy to online agents.
func (h *Hub) pushPolicy(deviceIDs ...string) {
	if len(deviceIDs) == 0 {
		h.mu.RLock()
		for id := range h.conns {
			deviceIDs = append(deviceIDs, id)
		}
		h.mu.RUnlock()
	}
	for _, id := range deviceIDs {
		if c := h.Get(id); c != nil {
			c.send(proto.Msg{Type: proto.TypePolicy, Data: proto.MustJSON(h.s.effectivePolicy(id))})
		}
	}
}

func (h *Hub) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}
