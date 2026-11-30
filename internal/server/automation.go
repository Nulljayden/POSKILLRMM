package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

// ---------- scripts ----------

type scriptReq struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Language    string `json:"language"`
	Content     string `json:"content"`
	Timeout     int    `json:"timeout"`
	OSFilter    string `json:"os_filter"`
}

var validLanguages = map[string]bool{"bash": true, "sh": true, "zsh": true, "python": true, "powershell": true, "cmd": true, "perl": true}

func (s *Server) handleListScripts(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,name,description,category,language,content,timeout,os_filter,created_by,updated_at FROM scripts ORDER BY category,name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, upd int64
		var to int
		var n, d, c, l, ct, osf, by string
		rows.Scan(&id, &n, &d, &c, &l, &ct, &to, &osf, &by, &upd)
		out = append(out, map[string]any{"id": id, "name": n, "description": d, "category": c, "language": l, "content": ct, "timeout": to, "os_filter": osf, "created_by": by, "updated_at": upd})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleSaveScript(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req scriptReq
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if req.Name == "" || !validLanguages[req.Language] {
		return errStatus(400, "name and a valid language are required")
	}
	if req.Timeout <= 0 {
		req.Timeout = 300
	}
	if id := r.PathValue("id"); id != "" {
		_, err := s.db.Exec(`UPDATE scripts SET name=?,description=?,category=?,language=?,content=?,timeout=?,os_filter=?,updated_at=? WHERE id=?`,
			req.Name, req.Description, req.Category, req.Language, req.Content, req.Timeout, req.OSFilter, now(), id)
		if err != nil {
			return err
		}
		s.audit(r, p, "script.update", req.Name, nil)
		writeJSON(w, map[string]string{"id": id})
		return nil
	}
	res, err := s.db.Exec(`INSERT INTO scripts(name,description,category,language,content,timeout,os_filter,created_by,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		req.Name, req.Description, req.Category, req.Language, req.Content, req.Timeout, req.OSFilter, p.Username, now())
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	s.audit(r, p, "script.create", req.Name, nil)
	writeJSON(w, map[string]int64{"id": id})
	return nil
}

func (s *Server) handleDeleteScript(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`DELETE FROM scripts WHERE id=?`, r.PathValue("id"))
	s.audit(r, p, "script.delete", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

// ---------- targets ----------

type target struct {
	All     bool     `json:"all"`
	Devices []string `json:"devices"`
	Groups  []int64  `json:"groups"`
	OS      string   `json:"os"` // optional filter: linux | windows | darwin
}

func (s *Server) resolveTarget(t target) []string {
	set := map[string]bool{}
	if t.All {
		rows, _ := s.db.Query(`SELECT id FROM devices WHERE kind<>'bmc'`)
		if rows != nil {
			for rows.Next() {
				var id string
				rows.Scan(&id)
				set[id] = true
			}
			rows.Close()
		}
	}
	for _, d := range t.Devices {
		set[d] = true
	}
	for _, g := range t.Groups {
		for _, gid := range s.groupDescendants(g) {
			rows, _ := s.db.Query(`SELECT device_id FROM device_group_members WHERE group_id=?`, gid)
			if rows != nil {
				for rows.Next() {
					var id string
					rows.Scan(&id)
					set[id] = true
				}
				rows.Close()
			}
		}
	}
	var out []string
	for id := range set {
		var osName, kind string
		if s.db.QueryRow(`SELECT os,kind FROM devices WHERE id=?`, id).Scan(&osName, &kind) != nil || kind == "bmc" {
			continue
		}
		if t.OS != "" && t.OS != osName {
			continue
		}
		out = append(out, id)
	}
	return out
}

// ---------- jobs ----------

type jobReq struct {
	ScriptID int64    `json:"script_id"`
	Name     string   `json:"name"`
	Language string   `json:"language"`
	Content  string   `json:"content"`
	Args     []string `json:"args"`
	Timeout  int      `json:"timeout"`
	Target   target   `json:"target"`
	Queue    bool     `json:"queue"` // run when offline devices reconnect
}

// createJob validates permissions per device and starts execution.
func (s *Server) createJob(p *Principal, req jobReq, trigger string) (int64, []string, error) {
	if req.ScriptID > 0 {
		var to int
		err := s.db.QueryRow(`SELECT name,language,content,timeout FROM scripts WHERE id=?`, req.ScriptID).Scan(&req.Name, &req.Language, &req.Content, &to)
		if err != nil {
			return 0, nil, errStatus(404, "script not found")
		}
		if req.Timeout <= 0 {
			req.Timeout = to
		}
	}
	if !validLanguages[req.Language] || req.Content == "" {
		return 0, nil, errStatus(400, "script language and content required")
	}
	if req.Timeout <= 0 {
		req.Timeout = 300
	}
	if req.Name == "" {
		req.Name = "Ad-hoc " + req.Language
	}
	devices := s.resolveTarget(req.Target)
	var denied []string
	var allowed []string
	for _, d := range devices {
		if p != nil {
			ok := s.canDevice(p, "scripts.run", d)
			if req.ScriptID == 0 {
				ok = ok && s.canDevice(p, "scripts.run_adhoc", d)
			}
			if !ok {
				denied = append(denied, d)
				continue
			}
		}
		allowed = append(allowed, d)
	}
	if len(allowed) == 0 {
		return 0, denied, errStatus(400, "no devices to run on (none matched or permission denied)")
	}
	by := "system"
	if p != nil {
		by = p.Username
	}
	var sid any
	if req.ScriptID > 0 {
		sid = req.ScriptID
	}
	res, err := s.db.Exec(`INSERT INTO jobs(name,script_id,language,content,args,timeout,trigger,created_by,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		req.Name, sid, req.Language, req.Content, jsonStr(req.Args), req.Timeout, trigger, by, now())
	if err != nil {
		return 0, nil, err
	}
	jobID, _ := res.LastInsertId()
	for _, d := range allowed {
		status := "pending"
		if !s.hub.Online(d) && !req.Queue {
			status = "offline"
		} else if !s.hub.Online(d) {
			status = "queued"
		}
		s.db.Exec(`INSERT INTO job_results(job_id,device_id,status) VALUES(?,?,?)`, jobID, d, status)
	}
	go s.executeJob(jobID)
	return jobID, denied, nil
}

var jobSem = make(chan struct{}, 50)

func (s *Server) executeJob(jobID int64) {
	rows, err := s.db.Query(`SELECT device_id FROM job_results WHERE job_id=? AND status='pending'`, jobID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	var wg sync.WaitGroup
	for _, d := range ids {
		wg.Add(1)
		go func(d string) {
			defer wg.Done()
			jobSem <- struct{}{}
			defer func() { <-jobSem }()
			s.runJobOn(jobID, d)
		}(d)
	}
	wg.Wait()
}

func (s *Server) runJobOn(jobID int64, deviceID string) {
	var lang, content, argsJ string
	var timeout int
	if err := s.db.QueryRow(`SELECT language,content,args,timeout FROM jobs WHERE id=?`, jobID).Scan(&lang, &content, &argsJ, &timeout); err != nil {
		return
	}
	var args []string
	json.Unmarshal([]byte(argsJ), &args)
	s.db.Exec(`UPDATE job_results SET status='running', started_at=? WHERE job_id=? AND device_id=?`, now(), jobID, deviceID)
	s.events.publish(Event{Type: "job.update", DeviceID: deviceID, Data: map[string]any{"job_id": jobID, "status": "running"}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout+30)*time.Second)
	defer cancel()
	raw, err := s.hub.Call(ctx, deviceID, "script.run", map[string]any{"language": lang, "content": content, "args": args, "timeout": timeout})
	status, code, stdout, stderr := "success", 0, "", ""
	if err != nil {
		status, stderr, code = "error", err.Error(), -1
	} else {
		var res struct {
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
			ExitCode int    `json:"exit_code"`
			TimedOut bool   `json:"timed_out"`
		}
		json.Unmarshal(raw, &res)
		stdout, stderr, code = res.Stdout, res.Stderr, res.ExitCode
		if res.TimedOut {
			status = "timeout"
		} else if code != 0 {
			status = "failed"
		}
	}
	s.db.Exec(`UPDATE job_results SET status=?, exit_code=?, stdout=?, stderr=?, finished_at=? WHERE job_id=? AND device_id=?`, status, code, stdout, stderr, now(), jobID, deviceID)
	s.events.publish(Event{Type: "job.update", DeviceID: deviceID, Data: map[string]any{"job_id": jobID, "status": status}})
}

// runQueuedJobs runs jobs queued for a device that just came online (max 24h old).
func (s *Server) runQueuedJobs(deviceID string) {
	time.Sleep(3 * time.Second)
	rows, err := s.db.Query(`SELECT r.job_id FROM job_results r JOIN jobs j ON j.id=r.job_id WHERE r.device_id=? AND r.status='queued' AND j.created_at>?`, deviceID, now()-86400)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		s.runJobOn(id, deviceID)
	}
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req jobReq
	if err := readJSON(r, &req); err != nil {
		return err
	}
	id, denied, err := s.createJob(p, req, "manual")
	if err != nil {
		return err
	}
	s.audit(r, p, "job.create", strconv.FormatInt(id, 10), map[string]any{"name": req.Name, "script_id": req.ScriptID, "target": req.Target})
	writeJSON(w, map[string]any{"id": id, "denied": denied})
	return nil
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, p *Principal) error {
	if !p.CanAny("jobs.view") {
		return errForbidden
	}
	rows, err := s.db.Query(`SELECT j.id,j.name,j.language,j.trigger,j.created_by,j.created_at,
		SUM(r.status='success'),SUM(r.status IN ('failed','error','timeout')),SUM(r.status IN ('pending','running','queued')),SUM(r.status='offline'),COUNT(r.device_id)
		FROM jobs j LEFT JOIN job_results r ON r.job_id=j.id GROUP BY j.id ORDER BY j.id DESC LIMIT 300`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, created int64
		var name, lang, trig, by string
		var ok, fail, run, off, total sql.NullInt64
		rows.Scan(&id, &name, &lang, &trig, &by, &created, &ok, &fail, &run, &off, &total)
		out = append(out, map[string]any{"id": id, "name": name, "language": lang, "trigger": trig, "created_by": by, "created_at": created,
			"success": ok.Int64, "failed": fail.Int64, "running": run.Int64, "offline": off.Int64, "total": total.Int64})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	var job struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Language  string `json:"language"`
		Content   string `json:"content"`
		Trigger   string `json:"trigger"`
		CreatedBy string `json:"created_by"`
		CreatedAt int64  `json:"created_at"`
	}
	if err := s.db.QueryRow(`SELECT id,name,language,content,trigger,created_by,created_at FROM jobs WHERE id=?`, id).
		Scan(&job.ID, &job.Name, &job.Language, &job.Content, &job.Trigger, &job.CreatedBy, &job.CreatedAt); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT r.device_id,COALESCE(d.name,r.device_id),r.status,r.exit_code,r.stdout,r.stderr,r.started_at,r.finished_at FROM job_results r LEFT JOIN devices d ON d.id=r.device_id WHERE r.job_id=?`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	results := []map[string]any{}
	for rows.Next() {
		var dev, name, st, so, se string
		var code sql.NullInt64
		var started, fin int64
		rows.Scan(&dev, &name, &st, &code, &so, &se, &started, &fin)
		if !s.canDevice(p, "jobs.view", dev) {
			continue
		}
		var c any
		if code.Valid {
			c = code.Int64
		}
		results = append(results, map[string]any{"device_id": dev, "device_name": name, "status": st, "exit_code": c, "stdout": so, "stderr": se, "started_at": started, "finished_at": fin})
	}
	writeJSON(w, map[string]any{"job": job, "results": results})
	return nil
}

func (s *Server) handleDeviceJobs(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id := r.PathValue("id")
	if !s.canDevice(p, "jobs.view", id) {
		return errForbidden
	}
	rows, err := s.db.Query(`SELECT j.id,j.name,j.language,j.created_by,j.created_at,r.status,r.exit_code,r.stdout,r.stderr,r.finished_at FROM job_results r JOIN jobs j ON j.id=r.job_id WHERE r.device_id=? ORDER BY j.id DESC LIMIT 100`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var jid, created, fin int64
		var name, lang, by, st, so, se string
		var code sql.NullInt64
		rows.Scan(&jid, &name, &lang, &by, &created, &st, &code, &so, &se, &fin)
		out = append(out, map[string]any{"job_id": jid, "name": name, "language": lang, "created_by": by, "created_at": created, "status": st, "exit_code": code.Int64, "stdout": so, "stderr": se, "finished_at": fin})
	}
	writeJSON(w, out)
	return nil
}

// ---------- schedules ----------

type scheduleReq struct {
	Name     string         `json:"name"`
	Action   string         `json:"action"` // script | speedtest | software_update | reboot | agent_update
	ScriptID int64          `json:"script_id"`
	Params   map[string]any `json:"params"`
	Cron     string         `json:"cron"`
	Target   target         `json:"target"`
	Enabled  bool           `json:"enabled"`
}

type scheduler struct {
	s  *Server
	mu sync.Mutex
	c  *cron.Cron
}

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func newScheduler(s *Server) *scheduler { return &scheduler{s: s} }

func (sc *scheduler) start() {
	sc.reload()
	go sc.autoSpeedtests()
}

func (sc *scheduler) reload() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.c != nil {
		sc.c.Stop()
	}
	sc.c = cron.New(cron.WithParser(cronParser))
	rows, err := sc.s.db.Query(`SELECT id,cron FROM schedules WHERE enabled=1`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var expr string
		rows.Scan(&id, &expr)
		id2 := id
		if _, err := sc.c.AddFunc(expr, func() { sc.s.runSchedule(id2) }); err != nil {
			log.Printf("schedule %d: bad cron %q: %v", id, expr, err)
		}
	}
	sc.c.Start()
}

func (s *Server) runSchedule(id int64) {
	var name, action, paramsJ, targetJ string
	var scriptID sql.NullInt64
	if err := s.db.QueryRow(`SELECT name,action,script_id,params,target FROM schedules WHERE id=?`, id).Scan(&name, &action, &scriptID, &paramsJ, &targetJ); err != nil {
		return
	}
	s.db.Exec(`UPDATE schedules SET last_run=? WHERE id=?`, now(), id)
	var t target
	json.Unmarshal([]byte(targetJ), &t)
	var params map[string]any
	json.Unmarshal([]byte(paramsJ), &params)
	s.audit(nil, nil, "schedule.run", name, action)
	switch action {
	case "script":
		_, _, err := s.createJob(nil, jobReq{ScriptID: scriptID.Int64, Target: t, Queue: true}, "schedule:"+name)
		if err != nil {
			log.Printf("schedule %q: %v", name, err)
		}
	case "speedtest":
		for _, d := range s.resolveTarget(t) {
			go s.runSpeedtest(d, "")
		}
	case "software_update":
		for _, d := range s.resolveTarget(t) {
			go func(d string) {
				ctx, cancel := ctxTimeout(7200)
				defer cancel()
				s.hub.Call(ctx, d, "sw.action", map[string]string{"action": "upgrade_all", "manager": "all"})
			}(d)
		}
	case "reboot":
		for _, d := range s.resolveTarget(t) {
			ctx, cancel := ctxTimeout(30)
			s.hub.Call(ctx, d, "sys.power", map[string]any{"action": "reboot", "delay": 60})
			cancel()
		}
	case "agent_update":
		for _, d := range s.resolveTarget(t) {
			go s.agentAction(d, "update")
		}
	}
}

// autoSpeedtests runs periodic speed tests according to group policy.
func (sc *scheduler) autoSpeedtests() {
	for range time.Tick(10 * time.Minute) {
		s := sc.s
		s.hub.mu.RLock()
		var ids []string
		for id := range s.hub.conns {
			ids = append(ids, id)
		}
		s.hub.mu.RUnlock()
		for _, id := range ids {
			pol := s.mergedPolicy(id)
			if pol.SpeedtestHours <= 0 || !pol.Features["speedtest"] {
				continue
			}
			var last sql.NullInt64
			s.db.QueryRow(`SELECT MAX(ts) FROM speedtests WHERE device_id=?`, id).Scan(&last)
			if now()-last.Int64 >= int64(pol.SpeedtestHours*3600) {
				s.runSpeedtest(id, pol.SpeedtestProvider)
			}
		}
	}
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request, p *Principal) error {
	rows, err := s.db.Query(`SELECT id,name,action,COALESCE(script_id,0),params,cron,target,enabled,last_run,created_by FROM schedules ORDER BY name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, sid, last int64
		var en int
		var n, a, pj, c, tj, by string
		rows.Scan(&id, &n, &a, &sid, &pj, &c, &tj, &en, &last, &by)
		next := int64(0)
		if sch, err := cronParser.Parse(c); err == nil && en == 1 {
			next = sch.Next(time.Now()).Unix()
		}
		out = append(out, map[string]any{"id": id, "name": n, "action": a, "script_id": sid, "params": json.RawMessage(pj), "cron": c, "target": json.RawMessage(tj), "enabled": en == 1, "last_run": last, "next_run": next, "created_by": by})
	}
	writeJSON(w, out)
	return nil
}

func (s *Server) handleSaveSchedule(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req scheduleReq
	if err := readJSON(r, &req); err != nil {
		return err
	}
	if _, err := cronParser.Parse(req.Cron); err != nil {
		return errStatus(400, "invalid cron expression: %v", err)
	}
	if req.Action == "" {
		req.Action = "script"
	}
	if req.Action == "script" && req.ScriptID == 0 {
		return errStatus(400, "choose a script")
	}
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	var sid any
	if req.ScriptID > 0 {
		sid = req.ScriptID
	}
	en := 0
	if req.Enabled {
		en = 1
	}
	if id := r.PathValue("id"); id != "" {
		if _, err := s.db.Exec(`UPDATE schedules SET name=?,action=?,script_id=?,params=?,cron=?,target=?,enabled=? WHERE id=?`, req.Name, req.Action, sid, jsonStr(req.Params), req.Cron, jsonStr(req.Target), en, id); err != nil {
			return err
		}
	} else {
		if _, err := s.db.Exec(`INSERT INTO schedules(name,action,script_id,params,cron,target,enabled,created_by) VALUES(?,?,?,?,?,?,?,?)`, req.Name, req.Action, sid, jsonStr(req.Params), req.Cron, jsonStr(req.Target), en, p.Username); err != nil {
			return err
		}
	}
	s.sched.reload()
	s.audit(r, p, "schedule.save", req.Name, req)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request, p *Principal) error {
	s.db.Exec(`DELETE FROM schedules WHERE id=?`, r.PathValue("id"))
	s.sched.reload()
	s.audit(r, p, "schedule.delete", r.PathValue("id"), nil)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}

func (s *Server) handleRunSchedule(w http.ResponseWriter, r *http.Request, p *Principal) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	go s.runSchedule(id)
	writeJSON(w, map[string]bool{"ok": true})
	return nil
}
