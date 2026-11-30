package server

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/nulljayden/poskillrmm/internal/proto"
)

func (s *Server) ingestMetrics(deviceID string, m *proto.Metrics) {
	ts := now()
	s.db.Exec(`INSERT INTO metrics(device_id,ts,cpu,mem,swap,disk,net_rx,net_tx,disk_r,disk_w,load1,procs,temp) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		deviceID, ts, m.CPU, m.MemPct, m.SwapPct, m.DiskPct, m.NetRx, m.NetTx, m.DiskR, m.DiskW, m.Load1, m.Procs, m.Temp)
	m.TS = ts
	s.db.Exec(`UPDATE devices SET latest=?, last_seen=? WHERE id=?`, jsonStr(m), ts, deviceID)
	s.events.publish(Event{Type: "metrics", DeviceID: deviceID, Data: m})
	s.alerts.evalMetrics(deviceID, m)
}

// handleDeviceMetrics returns time-bucketed averages for graphs.
func (s *Server) handleDeviceMetrics(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "metrics.view", id) {
		return errForbidden
	}
	rng, _ := strconv.ParseInt(r.URL.Query().Get("range"), 10, 64) // seconds
	if rng <= 0 {
		rng = 3600
	}
	if rng > 90*86400 {
		rng = 90 * 86400
	}
	bucket := rng / 300 // ~300 points
	if bucket < 1 {
		bucket = 1
	}
	from := now() - rng
	rows, err := s.db.Query(`SELECT (ts/?)*? AS b, AVG(cpu), AVG(mem), AVG(swap), MAX(disk), AVG(net_rx), AVG(net_tx), AVG(disk_r), AVG(disk_w), AVG(load1), AVG(temp), MAX(cpu)
		FROM metrics WHERE device_id=? AND ts>=? GROUP BY b ORDER BY b`, bucket, bucket, id, from)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := []string{"cpu", "mem", "swap", "disk", "net_rx", "net_tx", "disk_r", "disk_w", "load1", "temp", "cpu_max"}
	series := map[string][]float64{}
	var ts []int64
	for rows.Next() {
		var b int64
		vals := make([]*float64, len(keys))
		ptrs := []any{&b}
		for i := range vals {
			ptrs = append(ptrs, &vals[i])
		}
		rows.Scan(ptrs...)
		ts = append(ts, b)
		for i, k := range keys {
			v := 0.0
			if vals[i] != nil {
				v = *vals[i]
			}
			series[k] = append(series[k], v)
		}
	}
	writeJSON(w, map[string]any{"ts": ts, "series": series, "bucket": bucket})
	return nil
}

func (s *Server) handleDeviceSpeedtests(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "metrics.view", id) {
		return errForbidden
	}
	rows, err := s.db.Query(`SELECT ts,down,up,latency,jitter,provider,error FROM speedtests WHERE device_id=? ORDER BY ts DESC LIMIT 500`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var ts int64
		var d, u, l, j *float64
		var pr, e string
		rows.Scan(&ts, &d, &u, &l, &j, &pr, &e)
		out = append(out, map[string]any{"ts": ts, "down": d, "up": u, "latency": l, "jitter": j, "provider": pr, "error": e})
	}
	writeJSON(w, out)
	return nil
}

// runSpeedtest performs a speed test on a device and stores the result.
func (s *Server) runSpeedtest(deviceID, provider string) (map[string]any, error) {
	ctx, cancel := ctxTimeout(120)
	defer cancel()
	raw, err := s.hub.Call(ctx, deviceID, "speedtest.run", map[string]any{"provider": provider})
	if err != nil {
		s.db.Exec(`INSERT INTO speedtests(device_id,ts,provider,error) VALUES(?,?,?,?)`, deviceID, now(), provider, err.Error())
		return nil, err
	}
	var res struct {
		Provider string  `json:"provider"`
		Down     float64 `json:"down_mbps"`
		Up       float64 `json:"up_mbps"`
		Latency  float64 `json:"latency_ms"`
		Jitter   float64 `json:"jitter_ms"`
	}
	json.Unmarshal(raw, &res)
	s.db.Exec(`INSERT INTO speedtests(device_id,ts,down,up,latency,jitter,provider) VALUES(?,?,?,?,?,?,?)`, deviceID, now(), res.Down, res.Up, res.Latency, res.Jitter, res.Provider)
	out := map[string]any{}
	json.Unmarshal(raw, &out)
	s.events.publish(Event{Type: "speedtest", DeviceID: deviceID, Data: out})
	s.alerts.evalSpeedtest(deviceID, res.Down, res.Up, res.Latency)
	return out, nil
}

func (s *Server) handleRunSpeedtest(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "speedtest.run", id) {
		return errForbidden
	}
	var req struct{ Provider string }
	readJSON(r, &req)
	res, err := s.runSpeedtest(id, req.Provider)
	if err != nil {
		return err
	}
	s.audit(r, p, "device.speedtest", id, nil)
	writeJSON(w, res)
	return nil
}
