package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

const adminCookie = "tm_admin"

type adminServer struct {
	cfg       config
	db        *sql.DB
	snapshots func() ([]vehicleSnapshot, bool)
	mu        sync.Mutex
	sessions  map[string]time.Time
	places    journalPlaces
	failures  int
	reset     time.Time
}

func (a *adminServer) login(w http.ResponseWriter, r *http.Request, now time.Time) {
	var credentials struct{ Password string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&credentials) != nil {
		w.WriteHeader(400)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !now.Before(a.reset) {
		a.failures = 0
		a.reset = now.Add(time.Minute)
	}
	if a.failures >= 8 {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	provided, expected := sha256.Sum256([]byte(credentials.Password)), sha256.Sum256([]byte(a.cfg.adminPassword))
	if subtle.ConstantTimeCompare(provided[:], expected[:]) != 1 {
		a.failures++
		a.cfg.current().audit(r, "密码错误")
		w.WriteHeader(401)
		return
	}
	if a.sessions == nil {
		a.sessions = map[string]time.Time{}
	}
	for id, end := range a.sessions {
		if !now.Before(end) {
			delete(a.sessions, id)
		}
	}
	a.cfg.current().audit(r, "登录成功")
	token := rand.Text()
	a.sessions[token] = now.Add(8 * time.Hour)
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Path: "/admin/", Value: token, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: 28800})
	w.WriteHeader(204)
}

func (a *adminServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if a.cfg.adminPassword == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https://tile.openstreetmap.org; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	path := r.URL.Path
	if r.Method == "GET" {
		if kind := map[string]string{"/admin/": "text/html", "/admin/leaflet.js": "text/javascript", "/admin/leaflet.css": "text/css", "/admin/insights.js": "text/javascript", "/admin/admin.js": "text/javascript", "/admin/admin.css": "text/css"}[path]; kind != "" {
			name := path[len("/admin/"):]
			if name == "" {
				name = "admin.html"
			}
			raw, err := tripMapAssets.ReadFile("webmap/" + name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", kind+"; charset=utf-8")
			w.Write(raw)
			return
		}
	}
	// A custom request header requires a preflight for cross-origin JavaScript.
	if r.Header.Get("X-TeslaMate") != "admin" {
		w.WriteHeader(403)
		return
	}
	now := time.Now().In(a.cfg.reportZone)
	op := r.Method + " " + path
	if op == "POST /admin/login" {
		a.login(w, r, now)
		return
	}
	cookie, err := r.Cookie(adminCookie)
	if err != nil {
		w.WriteHeader(401)
		return
	}
	a.mu.Lock()
	valid := now.Before(a.sessions[cookie.Value])
	if op == "POST /admin/logout" || !valid {
		delete(a.sessions, cookie.Value)
	}
	a.mu.Unlock()
	if !valid {
		w.WriteHeader(401)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	cfg := a.cfg.current()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(40 * time.Second))
	switch op {
	case "GET /admin/api/navigation":
		a.mobileNavigation(w, r, cfg)
	case "GET /admin/api/personal", "POST /admin/api/personal":
		personalAPI(w, r, cfg)
	case "POST /admin/api/activity":
		a.activityRegister(w, r, cfg)
	case "POST /admin/api/apple":
		appleRegister(w, r, cfg)
	case "GET /admin/api/system":
		enc.Encode(systemInfo(cfg))
	case "GET /admin/api/journal", "POST /admin/api/journal":
		a.journal(w, r, cfg)
	case "GET /admin/api/dashboard":
		a.dashboard(w, r, cfg)
	case "GET /admin/api/atlas":
		a.atlasAPI(w, r, cfg)
	case "GET /admin/api/links", "POST /admin/api/links":
		a.linksAPI(w, r, cfg)
	case "GET /admin/api/finance", "POST /admin/api/finance":
		a.financeAPI(w, r, cfg)
	case "GET /admin/api/settings", "POST /admin/api/settings":
		a.settingsAPI(w, r)
	case "POST /admin/logout":
		http.SetCookie(w, &http.Cookie{Name: adminCookie, Path: "/admin/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(204)
	case "GET /admin/api/overview":
		vehicles, connected := a.snapshots()
		known := map[int]bool{}
		for _, v := range vehicles {
			known[v.id] = true
		}
		for id := range cfg.carIDs {
			if !known[id] {
				vehicles = append(vehicles, vehicleSnapshot{id: id, offline: true})
			}
		}
		if len(vehicles) == 0 && a.db != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if rows, e := a.db.QueryContext(ctx, "SELECT id,coalesce(name,'') FROM cars ORDER BY id LIMIT 100"); e == nil {
				defer rows.Close()
				for rows.Next() {
					v := vehicleSnapshot{offline: true}
					if rows.Scan(&v.id, &v.name) == nil {
						vehicles = append(vehicles, v)
					}
				}
			}
		}
		sort.Slice(vehicles, func(i, j int) bool { return vehicles[i].id < vehicles[j].id })
		cars := []map[string]any{}
		for _, v := range vehicles {
			if len(a.cfg.carIDs) > 0 && !a.cfg.carIDs[v.id] {
				continue
			}
			car := map[string]any{"id": v.id, "name": displayCar(v.id, v.name), "state": v.state, "offline": v.offline, "battery": v.battery, "range": v.ratedRangeKM, "km": v.odometer, "speed": v.telemetry.speed, "inside": v.telemetry.inside, "outside": v.telemetry.outside, "sentry": v.sentry, "locked": v.locked, "batteryAt": v.batteryAt.In(a.cfg.reportZone)}
			if cfg.on("mobile") {
				car["live"] = mobileSnapshot(cfg, v, now)
			}
			cars = append(cars, car)
		}
		enc.Encode(map[string]any{"connected": connected, "cars": cars, "now": now, "commands": vehicleCommandsForAdmin(), "flags": featureFlags(cfg)})
	case "GET /admin/api/week":
		id, err := strconv.Atoi(r.URL.Query().Get("car"))
		if err != nil || id < 1 || len(a.cfg.carIDs) > 0 && !a.cfg.carIDs[id] {
			w.WriteHeader(400)
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		selected := map[int]bool{id: true}
		start := midnight(now).AddDate(0, 0, -6)
		var samples map[int][]driveSample
		if a.db != nil {
			samples, err = readSamples(ctx, a.db, reportWindow{start: start, end: now}, selected, false, false)
		}
		type dayStats struct {
			Day        string
			KM, Energy *float64
			Sentry     int
		}
		var week [7]dayStats
		for i := range week {
			day := start.AddDate(0, 0, i)
			end := minTime(now, day.AddDate(0, 0, 1))
			total := driveTotals{}
			for _, d := range samples[id] {
				total.add(d, day, end)
			}
			loss, e := a.cfg.store.sentryTotals(day, end, selected)
			if e != nil {
				w.WriteHeader(500)
				return
			}
			week[i] = dayStats{Day: day.Format("01/02"), Sentry: loss[id]}
			if samples != nil && err == nil {
				week[i].KM = &total.km
				if total.pairedKM > 0 {
					week[i].Energy = &total.pairedEnergy
				}
			}
		}
		enc.Encode(week)
	case "GET /admin/api/records":
		records, err := a.cfg.outbox.records(a.cfg.carIDs)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		for i, r := range records {
			if label := labelFor(r.Kind); label != "" {
				records[i].Kind = label
			}
		}
		enc.Encode(records)
	case "POST /admin/api/retry":
		var body struct{ ID uint64 }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body) != nil || body.ID == 0 {
			w.WriteHeader(400)
			return
		}
		if err := a.cfg.outbox.requeue(body.ID, a.cfg.carIDs, now); err != nil {
			w.WriteHeader(409)
			return
		}
		w.WriteHeader(204)
	case "GET /admin/api/card":
		q := r.URL.Query()
		cmd := botCommand{name: q.Get("name"), date: q.Get("day")}
		if q.Get("page") != "" {
			cmd.page, err = strconv.Atoi(q.Get("page"))
			if err != nil || cmd.page < 1 {
				w.WriteHeader(400)
				return
			}
		}
		if q.Get("car") != "" {
			cmd.carID, err = strconv.Atoi(q.Get("car"))
			if err != nil || cmd.carID < 0 {
				w.WriteHeader(400)
				return
			}
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(35 * time.Second))
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		switch cmd.name {
		case "样例 · 停车掉电":
			enc.Encode(sampleSentryCard())
		case "样例 · 用车总结":
			enc.Encode(sampleUsageReport(now))
		case "样例 · 行程结束":
			style := mapStyle{lowWhKM: 150, highWhKM: 220}
			card, err := (feishu{}).tripCard(ctx, sampleTripEvent(now, style), style, false)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			enc.Encode(card)
		default:
			if !isVehicleCommand(cmd.name) {
				w.WriteHeader(400)
				return
			}
			enc.Encode(vehicleQueryCard(ctx, cmd, cfg, a.db, nil, a.snapshots, now))
		}
	default:
		http.NotFound(w, r)
	}
}

func vehicleCommandsForAdmin() []string {
	var names []string
	for _, cmd := range vehicleCommands {
		names = append(names, cmd.name)
	}
	return names
}
