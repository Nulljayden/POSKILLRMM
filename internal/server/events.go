package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Event is pushed live to connected browsers.
type Event struct {
	Type     string `json:"type"`
	DeviceID string `json:"device_id,omitempty"`
	Data     any    `json:"data,omitempty"`
	TS       int64  `json:"ts"`
}

type subscriber struct {
	p    *Principal
	ch   chan Event
	vis  map[string]bool
	visT time.Time
}

type EventBus struct {
	s    *Server
	mu   sync.Mutex
	subs map[*subscriber]bool
}

func newEventBus(s *Server) *EventBus { return &EventBus{s: s, subs: map[*subscriber]bool{}} }

func (b *EventBus) publish(e Event) {
	e.TS = time.Now().Unix()
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if e.DeviceID != "" && !b.visible(sub, e.DeviceID) {
			continue
		}
		select {
		case sub.ch <- e:
		default: // slow consumer, drop
		}
	}
}

func (b *EventBus) visible(sub *subscriber, deviceID string) bool {
	if sub.p.Can("devices.view") {
		return true
	}
	if time.Since(sub.visT) > 30*time.Second {
		sub.vis = map[string]bool{}
		sub.visT = time.Now()
	}
	v, ok := sub.vis[deviceID]
	if !ok {
		v = b.s.canDevice(sub.p, "devices.view", deviceID)
		sub.vis[deviceID] = v
	}
	return v
}

var browserUpgrader = websocket.Upgrader{
	ReadBufferSize:  32 << 10,
	WriteBufferSize: 64 << 10,
	CheckOrigin:     func(r *http.Request) bool { return true }, // checked in wsAuth (same-origin or bearer)
}

func (s *Server) handleEventsWS(w http.ResponseWriter, r *http.Request) {
	p, err := s.wsAuth(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	ws, err := browserUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	sub := &subscriber{p: p, ch: make(chan Event, 512), vis: map[string]bool{}, visT: time.Now()}
	s.events.mu.Lock()
	s.events.subs[sub] = true
	s.events.mu.Unlock()
	defer func() {
		s.events.mu.Lock()
		delete(s.events.subs, sub)
		s.events.mu.Unlock()
	}()
	go func() {
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				ws.Close()
				return
			}
		}
	}()
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case e := <-sub.ch:
			b, _ := json.Marshal(e)
			ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := ws.WriteMessage(websocket.TextMessage, b); err != nil {
				return
			}
		case <-ping.C:
			ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
