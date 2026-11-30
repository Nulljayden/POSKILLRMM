//go:build !no_speedtest

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

func init() {
	register("speedtest", map[string]rpcFunc{"speedtest.run": speedtestRun}, nil)
}

type speedResult struct {
	Provider string  `json:"provider"`
	Down     float64 `json:"down_mbps"`
	Up       float64 `json:"up_mbps"`
	Latency  float64 `json:"latency_ms"`
	Jitter   float64 `json:"jitter_ms"`
	Duration float64 `json:"duration"`
	Colo     string  `json:"colo,omitempty"`
}

type stProvider struct {
	name    string
	client  *http.Client
	down    func(bytes int) string
	up      string
	headers http.Header
}

func speedtestRun(ctx context.Context, a *Agent, raw json.RawMessage) (any, error) {
	var p struct {
		Provider string `json:"provider"`
		Seconds  int    `json:"seconds"`
		Streams  int    `json:"streams"`
	}
	json.Unmarshal(raw, &p)
	if p.Provider == "" || p.Provider == "auto" {
		p.Provider = a.Policy().SpeedtestProvider
	}
	if p.Seconds <= 0 || p.Seconds > 30 {
		p.Seconds = 8
	}
	if p.Streams <= 0 || p.Streams > 16 {
		p.Streams = 6
	}
	public := &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: false, MaxIdleConnsPerHost: 32}}
	cf := stProvider{
		name:   "cloudflare",
		client: public,
		down:   func(n int) string { return fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", n) },
		up:     "https://speed.cloudflare.com/__up",
	}
	srvTransport := a.http.Transport.(*http.Transport).Clone()
	srvTransport.MaxIdleConnsPerHost = 32
	srv := stProvider{
		name:    "server",
		client:  &http.Client{Transport: srvTransport},
		down:    func(n int) string { return fmt.Sprintf("%s/agent/speedtest/down?bytes=%d", a.baseURL(), n) },
		up:      a.baseURL() + "/agent/speedtest/up",
		headers: a.authHeader(),
	}
	order := []stProvider{cf, srv}
	if p.Provider == "server" {
		order = []stProvider{srv}
	} else if p.Provider == "cloudflare" {
		order = []stProvider{cf}
	}
	var lastErr error
	for _, prov := range order {
		r, err := runSpeedtest(ctx, prov, p.Seconds, p.Streams)
		if err == nil {
			return r, nil
		}
		lastErr = fmt.Errorf("%s: %w", prov.name, err)
	}
	return nil, lastErr
}

func runSpeedtest(ctx context.Context, p stProvider, secs, streams int) (*speedResult, error) {
	start := time.Now()
	res := &speedResult{Provider: p.name}
	// latency
	var lats []float64
	for i := 0; i < 10; i++ {
		req, _ := http.NewRequestWithContext(ctx, "GET", p.down(0), nil)
		for k, v := range p.headers {
			req.Header[k] = v
		}
		t := time.Now()
		resp, err := p.client.Do(req)
		if err != nil {
			if i == 0 {
				return nil, err
			}
			continue
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if res.Colo == "" {
			res.Colo = resp.Header.Get("cf-meta-colo")
		}
		if i > 0 { // first includes TLS handshake
			lats = append(lats, float64(time.Since(t).Microseconds())/1000)
		}
	}
	if len(lats) > 0 {
		sort.Float64s(lats)
		res.Latency = lats[len(lats)/2]
		var j float64
		for i := 1; i < len(lats); i++ {
			j += math.Abs(lats[i] - lats[i-1])
		}
		if len(lats) > 1 {
			res.Jitter = j / float64(len(lats)-1)
		}
	}
	res.Down = measure(ctx, p, secs, streams, false)
	res.Up = measure(ctx, p, secs, streams, true)
	res.Duration = time.Since(start).Seconds()
	if res.Down == 0 && res.Up == 0 {
		return nil, fmt.Errorf("no data transferred")
	}
	return res, nil
}

type countingReader struct {
	n   *atomic.Int64
	rem int64
	ctx context.Context
}

var zeroBuf = make([]byte, 64<<10)

func (c *countingReader) Read(b []byte) (int, error) {
	if c.rem <= 0 || c.ctx.Err() != nil {
		return 0, io.EOF
	}
	n := len(b)
	if n > len(zeroBuf) {
		n = len(zeroBuf)
	}
	if int64(n) > c.rem {
		n = int(c.rem)
	}
	copy(b, zeroBuf[:n])
	c.rem -= int64(n)
	c.n.Add(int64(n))
	return n, nil
}

// measure runs parallel transfers for the given duration and returns Mbit/s,
// ignoring the first second (TCP slow start).
func measure(ctx context.Context, p stProvider, secs, streams int, upload bool) float64 {
	var total atomic.Int64
	cctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	const chunk = 25 << 20
	for i := 0; i < streams; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64<<10)
			for cctx.Err() == nil {
				var req *http.Request
				if upload {
					req, _ = http.NewRequestWithContext(cctx, "POST", p.up, &countingReader{n: &total, rem: chunk, ctx: cctx})
					req.ContentLength = chunk
					req.Header.Set("Content-Type", "application/octet-stream")
				} else {
					req, _ = http.NewRequestWithContext(cctx, "GET", p.down(chunk*4), nil)
				}
				for k, v := range p.headers {
					req.Header[k] = v
				}
				resp, err := p.client.Do(req)
				if err != nil {
					return
				}
				if upload {
					io.Copy(io.Discard, resp.Body)
				} else {
					for {
						n, err := resp.Body.Read(buf)
						total.Add(int64(n))
						if err != nil {
							break
						}
					}
				}
				resp.Body.Close()
			}
		}()
	}
	// sample: skip first second
	time.Sleep(time.Second)
	b0, t0 := total.Load(), time.Now()
	wg.Wait()
	b1, t1 := total.Load(), time.Now()
	dt := t1.Sub(t0).Seconds()
	if dt <= 0 {
		return 0
	}
	return math.Round(float64(b1-b0)*8/dt/1e6*100) / 100
}
