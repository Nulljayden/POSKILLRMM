package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nulljayden/poskillrmm/internal/proto"
)

// Agent is the long-running device agent.
type Agent struct {
	cfg        *Config
	http       *http.Client // short requests
	streamHTTP *http.Client // no timeout, for streaming
	dialer     *websocket.Dialer

	mu        sync.RWMutex
	policy    proto.Policy
	out       chan proto.Msg // current control channel outbound queue (nil if disconnected)
	transport string

	pending   sync.Map // id -> chan proto.Msg (agent-initiated rpc; unused for now)
	wsFails   int
	pollUntil time.Time
	seq       atomic.Int64
	srvIdx    atomic.Int64
}

func New(cfg *Config) *Agent {
	a := &Agent{cfg: cfg}
	tlsCfg := a.tlsConfig()
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     tlsCfg,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        10,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
		DialContext:         (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	}
	a.http = &http.Client{Transport: tr, Timeout: 60 * time.Second}
	a.streamHTTP = &http.Client{Transport: tr}
	wsTLS := a.tlsConfig() // must not share with the HTTP/2 transport (ALPN)
	wsTLS.NextProtos = []string{"http/1.1"}
	a.dialer = &websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		TLSClientConfig:  wsTLS,
		HandshakeTimeout: 15 * time.Second,
		ReadBufferSize:   64 << 10,
		WriteBufferSize:  64 << 10,
	}
	// default policy until the server tells us otherwise: metrics only
	a.policy = proto.Policy{MetricsInterval: 15, InventoryInterval: 3600, Transport: "auto", Features: map[string]bool{}}
	return a
}

// tlsConfig verifies the server normally, or by pinned SHA-256 certificate
// fingerprint when the server uses a self-signed certificate.
func (a *Agent) tlsConfig() *tls.Config {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	pin := strings.ToLower(strings.ReplaceAll(a.cfg.CertPin, ":", ""))
	if pin != "" {
		// Trust the server if EITHER the normal CA check passes (e.g. Let's
		// Encrypt on the public name) OR the certificate matches the pinned
		// fingerprint (self-signed cert used for LAN IPs).
		c.InsecureSkipVerify = true
		c.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no server certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) == pin {
				return nil
			}
			opts := x509.VerifyOptions{DNSName: cs.ServerName, Intermediates: x509.NewCertPool()}
			for _, ic := range cs.PeerCertificates[1:] {
				opts.Intermediates.AddCert(ic)
			}
			if _, err := cs.PeerCertificates[0].Verify(opts); err == nil {
				return nil
			}
			return fmt.Errorf("server certificate not trusted and fingerprint does not match pin %s", pin)
		}
	}
	return c
}

// servers returns the primary server URL followed by fallbacks (e.g. LAN address).
func (a *Agent) servers() []string {
	out := []string{strings.TrimRight(a.cfg.Server, "/")}
	for _, f := range a.cfg.Fallbacks {
		if f = strings.TrimRight(strings.TrimSpace(f), "/"); f != "" && f != out[0] {
			out = append(out, f)
		}
	}
	return out
}

func (a *Agent) baseURL() string {
	sv := a.servers()
	i := int(a.srvIdx.Load())
	if i >= len(sv) {
		i = 0
	}
	return sv[i]
}

// nextServer switches to the next configured server address.
func (a *Agent) nextServer() {
	n := len(a.servers())
	if n > 1 {
		a.srvIdx.Store((a.srvIdx.Load() + 1) % int64(n))
		log.Printf("trying server address %s", a.baseURL())
	}
}

func (a *Agent) wsURL(path string) string {
	u, _ := url.Parse(a.baseURL() + path)
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	return u.String()
}

func (a *Agent) authHeader() http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+a.cfg.DeviceID+":"+a.cfg.Secret)
	h.Set("User-Agent", "PoskillRMM-Agent/"+Version)
	return h
}

func (a *Agent) Policy() proto.Policy {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.policy
}

func (a *Agent) localDisabled(f string) bool {
	for _, d := range a.cfg.DisabledFeatures {
		if d == f {
			return true
		}
	}
	return false
}

// featureAllowed: compiled in, not locally disabled, and permitted by server policy.
func (a *Agent) featureAllowed(f string) bool {
	if _, ok := features[f]; !ok {
		return false
	}
	if a.localDisabled(f) {
		return false
	}
	p := a.Policy()
	return p.Allowed(f)
}

// Enroll exchanges an enrollment token for a device identity.
func (a *Agent) Enroll() error {
	if a.cfg.EnrollToken == "" {
		return errors.New("no enrollment token configured")
	}
	inv := CollectInventory()
	body, _ := json.Marshal(map[string]any{
		"token":     a.cfg.EnrollToken,
		"inventory": inv,
		"features":  CompiledFeatures(),
		"version":   Version,
	})
	resp, err := a.http.Post(a.baseURL()+"/agent/enroll", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("enroll failed: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var r struct {
		DeviceID string `json:"device_id"`
		Secret   string `json:"secret"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return err
	}
	a.cfg.DeviceID, a.cfg.Secret, a.cfg.EnrollToken = r.DeviceID, r.Secret, ""
	return a.cfg.Save()
}

// Run connects and serves forever.
func (a *Agent) Run(ctx context.Context) error {
	if a.cfg.DeviceID == "" {
		for {
			err := a.Enroll()
			if err == nil {
				log.Printf("enrolled as device %s", a.cfg.DeviceID)
				break
			}
			log.Printf("enroll via %s: %v", a.baseURL(), err)
			a.nextServer()
			wait := time.Second // try the next address straight away
			if a.srvIdx.Load() == 0 {
				wait = 30 * time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
	}
	go a.metricsLoop(ctx)
	go a.inventoryLoop(ctx)

	backoff := time.Second
	for ctx.Err() == nil {
		t := a.chooseTransport()
		start := time.Now()
		var err error
		if t == "wss" {
			err = a.runWS(ctx)
			if err != nil && time.Since(start) < 10*time.Second {
				a.wsFails++
				if a.wsFails >= 3 && a.cfgTransport() == "auto" {
					log.Printf("websocket unavailable, falling back to HTTPS long-polling for 10 minutes")
					a.pollUntil = time.Now().Add(10 * time.Minute)
					a.wsFails = 0
				}
			} else {
				a.wsFails = 0
			}
		} else {
			err = a.runPoll(ctx)
		}
		if err != nil {
			log.Printf("control channel (%s via %s) closed: %v", t, a.baseURL(), err)
		}
		if time.Since(start) < 10*time.Second {
			a.nextServer() // unreachable: try the next address (e.g. LAN IP)
		} else if time.Since(start) > time.Minute {
			a.srvIdx.Store(0) // after a long session, prefer the primary address again
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		if backoff < 60*time.Second {
			backoff *= 2
		}
	}
	return ctx.Err()
}

func (a *Agent) cfgTransport() string {
	t := a.cfg.Transport
	if t == "" || t == "auto" {
		if p := a.Policy().Transport; p != "" {
			t = p
		}
	}
	if t == "" {
		t = "auto"
	}
	return t
}

// chooseTransport: WebSocket is the fastest (single persistent full-duplex
// connection), so it is the default. HTTPS long-polling is the fallback.
func (a *Agent) chooseTransport() string {
	switch a.cfgTransport() {
	case "wss":
		return "wss"
	case "https":
		return "https"
	}
	if time.Now().Before(a.pollUntil) {
		return "https"
	}
	return "wss"
}

func (a *Agent) hello(transport string) proto.Hello {
	return proto.Hello{
		DeviceID:      a.cfg.DeviceID,
		AgentVersion:  Version + "+" + selfBuildID,
		Features:      CompiledFeatures(),
		LocalDisabled: a.cfg.DisabledFeatures,
		Transport:     transport,
		Inventory:     CollectInventory(),
	}
}

func (a *Agent) setOut(ch chan proto.Msg, transport string) {
	a.mu.Lock()
	a.out = ch
	a.transport = transport
	a.mu.Unlock()
}

// Send queues a message on the active control channel (dropped if offline).
func (a *Agent) Send(m proto.Msg) bool {
	a.mu.RLock()
	ch := a.out
	a.mu.RUnlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- m:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

func (a *Agent) applyPolicy(raw json.RawMessage) {
	var p proto.Policy
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	if p.MetricsInterval < 5 {
		p.MetricsInterval = 15
	}
	if p.InventoryInterval < 60 {
		p.InventoryInterval = 3600
	}
	a.mu.Lock()
	a.policy = p
	a.mu.Unlock()
}

// ---------- WebSocket transport ----------

func (a *Agent) runWS(ctx context.Context) error {
	c, resp, err := a.dialer.DialContext(ctx, a.wsURL("/agent/ws"), a.authHeader())
	if err != nil {
		if resp != nil && resp.StatusCode == 401 {
			return fmt.Errorf("unauthorized (device removed or secret invalid): %w", err)
		}
		return err
	}
	defer c.Close()
	c.SetReadLimit(32 << 20)
	out := make(chan proto.Msg, 256)
	ctx2, cancel := context.WithCancel(ctx)
	defer cancel()

	// writer
	go func() {
		ping := time.NewTicker(30 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx2.Done():
				return
			case m := <-out:
				c.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if err := c.WriteJSON(m); err != nil {
					c.Close()
					return
				}
			case <-ping.C:
				c.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := c.WriteMessage(websocket.PingMessage, nil); err != nil {
					c.Close()
					return
				}
			}
		}
	}()
	out <- proto.Msg{Type: proto.TypeHello, Data: proto.MustJSON(a.hello("wss"))}
	a.setOut(out, "wss")
	defer a.setOut(nil, "")
	log.Printf("connected to %s via WebSocket", a.baseURL())

	c.SetPongHandler(func(string) error { c.SetReadDeadline(time.Now().Add(120 * time.Second)); return nil })
	for {
		c.SetReadDeadline(time.Now().Add(120 * time.Second))
		var m proto.Msg
		if err := c.ReadJSON(&m); err != nil {
			return err
		}
		a.handle(ctx2, m)
	}
}

// ---------- HTTPS long-poll transport ----------

func (a *Agent) runPoll(ctx context.Context) error {
	b, _ := json.Marshal(proto.Msg{Type: proto.TypeHello, Data: proto.MustJSON(a.hello("https"))})
	req, _ := http.NewRequestWithContext(ctx, "POST", a.baseURL()+"/agent/poll/hello", bytes.NewReader(b))
	req.Header = a.authHeader()
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("poll hello: %s", resp.Status)
	}
	out := make(chan proto.Msg, 256)
	a.setOut(out, "https")
	defer a.setOut(nil, "")
	log.Printf("connected to %s via HTTPS long-polling", a.baseURL())
	ctx2, cancel := context.WithCancel(ctx)
	defer cancel()

	// pusher: batches outbound messages
	errCh := make(chan error, 2)
	go func() {
		for {
			var batch []proto.Msg
			select {
			case <-ctx2.Done():
				return
			case m := <-out:
				batch = append(batch, m)
			}
			// coalesce for a moment
			timer := time.After(100 * time.Millisecond)
		coalesce:
			for len(batch) < 100 {
				select {
				case m := <-out:
					batch = append(batch, m)
				case <-timer:
					break coalesce
				}
			}
			body, _ := json.Marshal(batch)
			req, _ := http.NewRequestWithContext(ctx2, "POST", a.baseURL()+"/agent/poll/push", bytes.NewReader(body))
			req.Header = a.authHeader()
			req.Header.Set("Content-Type", "application/json")
			resp, err := a.http.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				errCh <- fmt.Errorf("push: %s", resp.Status)
				return
			}
		}
	}()
	// poller
	go func() {
		for {
			req, _ := http.NewRequestWithContext(ctx2, "GET", a.baseURL()+"/agent/poll", nil)
			req.Header = a.authHeader()
			resp, err := a.http.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			if resp.StatusCode != 200 {
				resp.Body.Close()
				errCh <- fmt.Errorf("poll: %s", resp.Status)
				return
			}
			var msgs []proto.Msg
			err = json.NewDecoder(resp.Body).Decode(&msgs)
			resp.Body.Close()
			if err != nil {
				errCh <- err
				return
			}
			for _, m := range msgs {
				a.handle(ctx2, m)
			}
			// periodically try to upgrade back to websocket
			if a.cfgTransport() == "auto" && time.Now().After(a.pollUntil) {
				errCh <- errors.New("retrying websocket")
				return
			}
		}
	}()
	return <-errCh
}

// ---------- dispatch ----------

func (a *Agent) handle(ctx context.Context, m proto.Msg) {
	switch m.Type {
	case proto.TypeWelcome, proto.TypePolicy:
		a.applyPolicy(m.Data)
	case proto.TypePing:
		a.Send(proto.Msg{Type: proto.TypePong, ID: m.ID})
	case proto.TypeRPC:
		go a.handleRPC(ctx, m)
	}
}

func (a *Agent) reply(id string, v any, err error) {
	r := proto.Msg{Type: proto.TypeResult, ID: id}
	if err != nil {
		r.Error = err.Error()
	} else {
		r.Data = proto.MustJSON(v)
	}
	a.Send(r)
}

func (a *Agent) handleRPC(ctx context.Context, m proto.Msg) {
	defer func() {
		if r := recover(); r != nil {
			a.reply(m.ID, nil, fmt.Errorf("agent panic: %v", r))
		}
	}()
	switch m.Method {
	case "agent.info":
		a.reply(m.ID, map[string]any{
			"version": Version, "features": CompiledFeatures(), "policy": a.Policy(),
			"local_disabled": a.cfg.DisabledFeatures, "transport": a.transport,
		}, nil)
		return
	case "inventory":
		a.reply(m.ID, CollectInventory(), nil)
		return
	case "metrics.now":
		a.reply(m.ID, CollectMetrics(), nil)
		return
	case "stream.open":
		var so proto.StreamOpen
		if err := json.Unmarshal(m.Data, &so); err != nil {
			a.reply(m.ID, nil, err)
			return
		}
		fname, ok := streamIndex[so.Kind]
		if !ok {
			a.reply(m.ID, nil, fmt.Errorf("stream %q not supported by this agent build", so.Kind))
			return
		}
		if !a.featureAllowed(fname) {
			a.reply(m.ID, nil, fmt.Errorf("feature %q is disabled on this device", fname))
			return
		}
		a.reply(m.ID, map[string]bool{"ok": true}, nil)
		go a.serveStream(ctx, so, features[fname].streams[so.Kind])
		return
	}
	fname, ok := rpcIndex[m.Method]
	if !ok {
		a.reply(m.ID, nil, fmt.Errorf("method %q not supported by this agent build", m.Method))
		return
	}
	if !a.featureAllowed(fname) {
		a.reply(m.ID, nil, fmt.Errorf("feature %q is disabled on this device", fname))
		return
	}
	res, err := features[fname].rpcs[m.Method](ctx, a, m.Data)
	a.reply(m.ID, res, err)
}

// ---------- streams (dial-back) ----------

func (a *Agent) serveStream(ctx context.Context, so proto.StreamOpen, fn streamFunc) {
	fc, err := a.dialStream(ctx, so)
	if err != nil {
		log.Printf("stream %s (%s): dial failed: %v", so.SID, so.Kind, err)
		return
	}
	defer fc.Close()
	if err := fn(ctx, a, so.Params, fc); err != nil {
		fc.WriteFrame(proto.FrameText, proto.MustJSON(map[string]string{"error": err.Error()}))
	}
}

func (a *Agent) dialStream(ctx context.Context, so proto.StreamOpen) (proto.FrameConn, error) {
	t := so.Transport
	if t == "" {
		a.mu.RLock()
		t = a.transport
		a.mu.RUnlock()
	}
	q := "?sid=" + url.QueryEscape(so.SID)
	if t != "https" {
		c, _, err := a.dialer.DialContext(ctx, a.wsURL("/agent/stream"+q), a.authHeader())
		if err == nil {
			return proto.NewWSFrameConn(c), nil
		}
		log.Printf("stream websocket failed (%v), trying HTTPS streaming", err)
	}
	// HTTPS streaming: a long-lived GET for server->agent frames and a chunked
	// POST for agent->server frames.
	sctx, cancel := context.WithCancel(ctx)
	req, _ := http.NewRequestWithContext(sctx, "GET", a.baseURL()+"/agent/stream/down"+q, nil)
	req.Header = a.authHeader()
	resp, err := a.streamHTTP.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("stream down: %s", resp.Status)
	}
	pr, pw := io.Pipe()
	up, _ := http.NewRequestWithContext(sctx, "POST", a.baseURL()+"/agent/stream/up"+q, pr)
	up.Header = a.authHeader()
	up.Header.Set("Content-Type", "application/octet-stream")
	go func() {
		r, err := a.streamHTTP.Do(up)
		if err == nil {
			r.Body.Close()
		}
		cancel()
	}()
	return &proto.PipeFrameConn{R: resp.Body, W: pw, OnClose: cancel}, nil
}

// ---------- periodic loops ----------

func (a *Agent) metricsLoop(ctx context.Context) {
	// prime CPU/net counters
	CollectMetrics()
	for {
		iv := time.Duration(a.Policy().MetricsInterval) * time.Second
		if iv < 5*time.Second {
			iv = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(iv):
		}
		m := CollectMetrics()
		a.Send(proto.Msg{Type: proto.TypeMetrics, Data: proto.MustJSON(m)})
	}
}

func (a *Agent) inventoryLoop(ctx context.Context) {
	for {
		iv := time.Duration(a.Policy().InventoryInterval) * time.Second
		if iv < time.Minute {
			iv = time.Hour
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(iv):
		}
		a.Send(proto.Msg{Type: proto.TypeInventory, Data: proto.MustJSON(CollectInventory())})
	}
}

// Event sends an async event (e.g. job output) to the server.
func (a *Agent) Event(kind string, data any) {
	a.Send(proto.Msg{Type: proto.TypeEvent, Method: kind, Data: proto.MustJSON(data)})
}
