package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func mobileSnapshot(c config, v vehicleSnapshot, now time.Time) map[string]any {
	ch := v.charge
	m := map[string]any{"sensors": v.sensors, "issues": v.issues, "electric": c.prices.electric, "tires": []*float64{v.tires.wheels[0].pressure, v.tires.wheels[1].pressure, v.tires.wheels[2].pressure, v.tires.wheels[3].pressure}}
	var latest time.Time
	var tireTimes [4]*int64
	var tireWarnings [4]bool
	for i, wheel := range v.tires.wheels {
		tireWarnings[i] = wheel.warning
		if wheel.pressure != nil && !wheel.at.IsZero() {
			ms := wheel.at.UnixMilli()
			tireTimes[i] = &ms
		}
		if wheel.pressure != nil && wheel.at.After(latest) {
			latest = wheel.at
		}
	}
	m["tireTimes"], m["tireWarnings"] = tireTimes, tireWarnings
	if !latest.IsZero() {
		m["tiresAt"] = latest.In(c.reportZone)
	}
	if v.state == "charging" {
		m["power"], m["amps"], m["volts"], m["target"], m["added"] = ch.powerKW, ch.current, ch.voltage, ch.target, ch.energy
		if ch.finishEstimate.After(now) {
			m["finish"] = ch.finishEstimate.In(c.reportZone)
		}
	} else if v.state != "driving" {
		start := v.session.Start
		if start.IsZero() {
			start = v.telemetry.parkedAt
		}
		if !start.IsZero() {
			m["since"] = start.In(c.reportZone)
		}
		if v.session.Battery != nil && v.battery != nil {
			m["loss"] = *v.session.Battery - *v.battery
		}
		if v.session.Range != nil && v.ratedRangeKM != nil {
			m["lostKM"] = *v.session.Range - *v.ratedRangeKM
		}
	}
	place := !c.on("privacy") && c.on("maps")
	if place {
		m["place"] = v.fence
		if v.fix != nil {
			m["fix"] = browserPoint(*v.fix)
		}
		if !v.telemetry.fixAt.IsZero() {
			m["fixAt"] = v.telemetry.fixAt.In(c.reportZone)
		}
		if n := v.nav; n != nil && v.state == "driving" {
			m["destination"], m["remaining"], m["minutes"], m["arrival"] = n.name, n.km, n.minutes, n.arrival
		}
	}
	if v.route != nil && v.state == "driving" {
		r := *v.route
		r.ended = now
		m["since"] = r.started.In(c.reportZone)
		var km float64
		for _, leg := range r.legs {
			km += leg.km
		}
		if km > 0 {
			m["distance"] = km
			m["energy"] = r.measuredEnergy()
		}
		if place {
			m["path"] = thinTrace(r.series, 140)
			m["powerHistory"] = recentPower(r.series, now)
		}
	}
	return m
}

type mobilePowerSample struct {
	Time int64    `json:"time"`
	KW   *float64 `json:"kw"`
	Gap  bool     `json:"gap"`
}

// Use the original recent intervals, not the simplified map polyline.
// Keep missing samples and explicit gaps so charts never bridge a disconnect.
func recentPower(series []tripPoint, now time.Time) []mobilePowerSample {
	cutoff := now.Add(-time.Minute).UnixMilli()
	start := len(series)
	for start > 0 && len(series)-start < 240 && series[start-1].At >= cutoff {
		start--
	}
	out := make([]mobilePowerSample, 0, len(series)-start)
	for _, point := range series[start:] {
		out = append(out, mobilePowerSample{Time: point.At, KW: point.Power, Gap: point.Gap})
	}
	return out
}

// Use largest-triangle-three-buckets on the map plane. Fixed strides cut
// across corners. Always preserve endpoints and gaps, even in skipped blocks.
func thinTrace(in []tripPoint, limit int) []tripPoint {
	if len(in) <= limit || len(in) < 3 {
		return in
	}
	limit = max(limit, 2)
	out := make([]tripPoint, 1, limit)
	out[0] = in[0]
	last := 0
	emit := func(i int) {
		p := in[i]
		for j := last + 1; j < i; j++ {
			p.Gap = p.Gap || in[j].Gap
		}
		out = append(out, p)
		last = i
	}
	for b := 0; b < limit-2; b++ {
		bound := func(k int) int { return min(len(in), 1+k*(len(in)-2)/(limit-2)) }
		start, end, next := bound(b), bound(b+1), bound(b+2)
		var x, y float64
		for j := end; j < next; j++ {
			x += in[j].Point[0]
			y += in[j].Point[1]
		}
		prev := in[last].Point
		x = x/float64(next-end) - prev[0]
		y = y/float64(next-end) - prev[1]
		best, area := start, -1.0
		for j := start; j < end; j++ {
			p := in[j].Point
			if a := math.Abs((p[0]-prev[0])*y - (p[1]-prev[1])*x); a > area {
				best, area = j, a
			}
		}
		emit(best)
	}
	emit(len(in) - 1)
	return out
}

type journeyRow struct {
	Mean                                              routeMean
	ID                                                int
	Start, End, From, To                              string
	KM, Minutes                                       float64
	Energy, Achievement, Peak, Recovered, Idle, Price *float64
	Before, After                                     *int
	Points                                            []tripPoint
	Levels                                            []energyLevel
	Spans                                             [][2]int64
	Comparison                                        string
}

func (a *adminServer) journal(w http.ResponseWriter, r *http.Request, c config) {
	id, period, err := parsePeriod(r, c)
	if err != nil || !c.on("mobile") || a.db == nil {
		http.Error(w, "请检查日期、车辆、数据库和移动端开关", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	q := r.URL.Query()
	detail, _ := strconv.Atoi(q.Get("trip"))
	if (q.Has("trip") && detail < 1) || (r.Method == "POST" && (detail < 1 || !c.on("maps"))) {
		w.WriteHeader(400)
		return
	}
	near, _ := strconv.ParseInt(q.Get("near"), 10, 64)
	if q.Has("near") {
		if near <= 0 || r.Method != "GET" || detail != 0 || time.Unix(near, 0).Before(period.start) || !time.Unix(near, 0).Before(period.end) {
			w.WriteHeader(400)
			return
		}
		period.start = period.start.AddDate(0, 0, -2)
	}
	data, err := readSamples(ctx, a.db, period, map[int]bool{id: true}, false, !c.on("privacy"))
	if err != nil {
		w.WriteHeader(500)
		return
	}
	if !c.on("privacy") && c.on("maps") {
		a.places.restore(data[id])
		if c.on("addressCache") {
			restoreStops(c.store, data[id], time.Now())
		}
	}
	var list []historicalDrive
	search := strings.ToLower(strings.TrimSpace(q.Get("search")))
	matches := map[int]bool{}
	for _, raw := range strings.Split(q.Get("matches"), ",") {
		if id, e := strconv.Atoi(raw); e == nil && id > 0 {
			matches[id] = true
		}
	}
	stars := map[int]bool{}
	for _, part := range strings.Split(q.Get("stars"), ",") {
		if n, e := strconv.Atoi(part); e == nil {
			stars[n] = true
		}
	}
	for _, s := range data[id] {
		if s.start.Before(period.start) || detail != 0 && s.id != detail {
			continue
		}
		if search != "" && !matches[s.id] && !strings.Contains(strings.ToLower(s.origin+" "+s.destination+" "+s.start.In(c.reportZone).Format(time.DateOnly)), search) {
			continue
		}
		switch q.Get("filter") {
		case "远途":
			if s.distance.Float64 < 50 {
				continue
			}
		case "高能耗":
			if !s.energy.Valid || s.distance.Float64 <= 0 || s.energy.Float64*1000/s.distance.Float64 < 200 {
				continue
			}
		case "收藏":
			if !stars[s.id] {
				continue
			}
		}
		list = append(list, s.historicalDrive)
	}
	if near > 0 {
		best := 301.0
		var match []historicalDrive
		for _, d := range list {
			if delta := math.Abs(float64(d.end.Unix() - near)); delta < best {
				match = []historicalDrive{d}
				best = delta
			}
		}
		list = match
	}
	days := map[string]*daySummary{}
	for _, d := range list {
		day := d.start.In(c.reportZone).Format(time.DateOnly)
		if days[day] == nil {
			days[day] = &daySummary{Day: day}
		}
		v := days[day]
		v.Drives++
		v.KM += d.distance.Float64
		v.Minutes += d.end.Sub(d.start).Minutes()
		if validTripMetric(d.energy) {
			v.KWh += d.energy.Float64
		} else {
			v.Missing++
		}
	}
	slices.Reverse(list)
	total := len(list)
	if detail > 0 && total != 1 {
		w.WriteHeader(404)
		return
	}
	page, _ := strconv.Atoi(q.Get("page"))
	start := min(total, max(0, min(page, total))*8)
	size := 8
	if q.Get("latest") == "1" {
		size = 1
	}
	list = list[start:min(start+size, total)]
	if len(list) > 0 && loadDriveTraces(ctx, a.db, list) != nil {
		w.WriteHeader(500)
		return
	}
	deferred := r.Method == "GET" && q.Get("quick") == "1" && c.on("maps") && !c.on("privacy") && c.mapStyle.amap != nil
	if !deferred {
		a.places.resolve(ctx, c, list)
	}
	if !c.on("privacy") && c.current().on("privacy") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	result := []journeyRow{}
	for _, d := range list {
		trace := d.route
		row := journeyRow{ID: d.id, Start: d.start.In(c.reportZone).Format("2006-01-02 15:04"), End: d.end.In(c.reportZone).Format("2006-01-02 15:04"), From: d.origin, To: d.destination, KM: d.distance.Float64, Minutes: d.end.Sub(d.start).Minutes()}
		if validTripMetric(d.energy) {
			row.Energy = &d.energy.Float64
			if c.prices.electric > 0 {
				cost := d.energy.Float64 * c.prices.electric
				row.Price = &cost
			}
		}
		legs, km, levels := trace.energyLegs(c.mapStyle.lowWhKM, c.mapStyle.highWhKM)
		if trace.hasCompleteGPS() && km > 0 && d.dropKM >= .1 {
			ratio := 100 * km / d.dropKM
			row.Achievement = &ratio
		}
		if len(trace.series) > 0 {
			row.Before = trace.series[0].Battery
			row.After = trace.series[len(trace.series)-1].Battery
		}
		if r.Method == "POST" {
			btn, ok := c.mapStyle.pages.button(&trace, legs, levels, [2]string{row.From, row.To}, c.mapStyle)
			if !ok {
				http.Error(w, "交互地图未配置或没有定位记录", 400)
				return
			}
			json.NewEncoder(w).Encode(btn.URL)
			return
		}
		if detail > 0 {
			row.metrics(trace)
			if !c.on("privacy") {
				row.Comparison = compareDrive(ctx, a.db, id, &tripMetrics{driveID: d.id, startAt: d.start, endAt: d.end, distance: &row.KM, energy: row.Energy}, &row.Mean)
			}
		}
		if c.on("maps") {
			points := trace.series
			if c.on("privacy") {
				zones, e := c.zones()
				if e != nil {
					w.WriteHeader(500)
					return
				}
				points = clipSamples(points, zones)
			}
			if detail > 0 {
				row.Points = thinTrace(points, 3500)
				row.Levels = levels
				for _, l := range legs {
					if len(row.Spans) == 0 || row.Spans[len(row.Spans)-1][1] != int64(l.band) {
						row.Spans = append(row.Spans, [2]int64{l.from.at.UnixMilli(), int64(l.band)})
					}
				}
			} else {
				row.Points = thinTrace(points, 160)
			}
		}
		result = append(result, row)
	}
	json.NewEncoder(w).Encode(map[string]any{"rows": result, "total": total, "days": days, "deferred": deferred})
}

func (row *journeyRow) metrics(t tripMap) {
	var regen, idle, seen, powered float64
	for i, p := range t.series {
		if p.Speed != nil && (row.Peak == nil || *row.Peak < *p.Speed) {
			row.Peak = p.Speed
		}
		if i == 0 || p.Gap {
			continue
		}
		prev := t.series[i-1]
		dt := float64(p.At-prev.At) / 1000
		if dt <= 0 || dt > maxGPSGap.Seconds() {
			continue
		}
		if p.Speed != nil && prev.Speed != nil {
			seen += dt
			if *p.Speed < 1 && *prev.Speed < 1 {
				idle += dt / 60
			}
		}
		if p.Power != nil {
			regen += p.Recovered / 1000
			powered += dt
		}
	}
	if seen >= row.Minutes*54 {
		row.Idle = &idle
	}
	if powered >= row.Minutes*54 {
		row.Recovered = &regen
	}
}

// Use the same cached Amap plan as the live browser map. Only an open
// foreground map makes this request, never a background status refresh.
func (a *adminServer) mobileNavigation(w http.ResponseWriter, r *http.Request, c config) {
	id, err := strconv.Atoi(r.URL.Query().Get("car"))
	if err != nil || id <= 0 || len(c.carIDs) > 0 && !c.carIDs[id] || !c.on("mobile") || !c.on("maps") || c.on("privacy") {
		w.WriteHeader(403)
		return
	}
	cars, connected := a.snapshots()
	var out browserTrip
	for _, v := range cars {
		if !connected || v.offline || v.id != id || v.state != "driving" || v.route == nil || v.route.live == nil {
			continue
		}
		v.route.live.addTelemetry(r.Context(), &out, v.route.last, c.mapStyle.amap, time.Now())
		break
	}
	if a.cfg.current().on("privacy") {
		w.WriteHeader(403)
		return
	}
	json.NewEncoder(w).Encode(out.Navigation)
}
