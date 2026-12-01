package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Background tasks: long operations (software installs/updates, quick-install
// apps, agent updates) return a task ID immediately and the browser polls it.
// Reverse proxies such as Cloudflare cut requests off after ~100 seconds.
type bgTask struct {
	mu      sync.Mutex
	owner   int64
	done    bool
	result  json.RawMessage
	err     string
	status  int
	created time.Time
}

var tasks sync.Map // id -> *bgTask

func init() {
	go func() {
		for range time.Tick(10 * time.Minute) {
			tasks.Range(func(k, v any) bool {
				if time.Since(v.(*bgTask).created) > 6*time.Hour {
					tasks.Delete(k)
				}
				return true
			})
		}
	}()
}

func (s *Server) startTask(p *Principal, fn func() (any, error)) string {
	id := randToken(12)
	t := &bgTask{owner: p.UserID, created: time.Now()}
	tasks.Store(id, t)
	go func() {
		v, err := fn()
		t.mu.Lock()
		defer t.mu.Unlock()
		t.done = true
		if err != nil {
			t.err, t.status = err.Error(), 500
			if ae, ok := err.(apiErr); ok {
				t.status = ae.code
			}
			return
		}
		switch r := v.(type) {
		case json.RawMessage:
			t.result = r
		default:
			t.result, _ = json.Marshal(v)
		}
	}()
	return id
}

func wantsAsync(r *http.Request) bool { return r.URL.Query().Get("async") == "1" }

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request, p *Principal) error {
	v, ok := tasks.Load(r.PathValue("id"))
	if !ok {
		return errNotFound
	}
	t := v.(*bgTask)
	if t.owner != p.UserID {
		return errForbidden
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]any{"done": t.done, "elapsed": int(time.Since(t.created).Seconds())}
	if t.done {
		if t.err != "" {
			out["error"], out["status"] = t.err, t.status
		} else {
			out["result"] = t.result
		}
	}
	writeJSON(w, out)
	return nil
}
