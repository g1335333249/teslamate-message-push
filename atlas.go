package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

func masked(p [2]float64, zones []privacyZone) bool {
	for _, z := range zones {
		if distanceKM(coordinate{p[0], p[1]}, z.center)*1000 <= z.meters+1 {
			return true
		}
	}
	return false
}

func clipSamples(points []tripPoint, z []privacyZone) []tripPoint {
	if len(z) == 0 {
		return points
	}
	out := make([]tripPoint, 0, len(points))
	gap := false
	for _, p := range points {
		if masked(p.Point, z) {
			gap = true
			continue
		}
		if gap {
			p.Gap = true
			p.Power = nil
			p.Recovered = 0
			gap = false
		}
		out = append(out, p)
	}
	return out
}

func (t *browserTrip) hidePlaces(zones []privacyZone) {
	t.Navigation = nil
	t.Samples = clipSamples(t.Samples, zones)
	t.From = nil
	t.To = nil
	if t.Current != nil && (masked(t.Current.Point, zones)) {
		t.Current = nil
	}
	var first, last *browserWaypoint
	var parts []browserSegment
	for _, seg := range t.Segments {
		var line [][2]float64
		flush := func() {
			if len(line) > 1 {
				parts = append(parts, browserSegment{Band: seg.Band, Points: line})
			}
			line = nil
		}
		for _, p := range seg.Points {
			if masked(p, zones) {
				flush()
				continue
			}
			if first == nil {
				first = &browserWaypoint{Point: p}
			}
			last = &browserWaypoint{Point: p}
			line = append(line, p)
		}
		flush()
	}
	t.Segments = parts
	if len(t.Samples) > 0 {
		first = &browserWaypoint{Point: t.Samples[0].Point}
		last = &browserWaypoint{Point: t.Samples[len(t.Samples)-1].Point}
	}
	t.From = first
	if t.State != "driving" {
		t.To = last
	}
}

type atlasTrip struct {
	ID     int
	Date   string
	KM     float64
	Points []tripPoint
}

type atlasData struct {
	Trips  []atlasTrip
	Cities map[string]int
	Count  int
}

func readAtlas(ctx context.Context, db *sql.DB, c config, id int, w reportWindow, selected map[int]bool, view string) (atlasData, error) {
	var data atlasData
	if db == nil {
		return data, fmt.Errorf("需配置数据库")
	}
	samples, err := readSamples(ctx, db, w, map[int]bool{id: true}, false, false)
	if err != nil {
		return data, err
	}
	var list []historicalDrive
	for _, s := range samples[id] {
		if s.start.Before(w.start) || len(selected) > 0 && !selected[s.id] {
			continue
		}
		list = append(list, s.historicalDrive)
	}
	data.Count = len(list)
	if view == "footprint" && !c.on("privacy") {
		data.Cities = map[string]int{}
		rows, e := db.QueryContext(ctx, `SELECT concat_ws(' ',a.state,a.city),count(distinct d.id) FROM drives d JOIN addresses a ON a.id in (d.start_address_id,d.end_address_id) WHERE d.car_id=$1 AND d.start_date>=$2 AND d.start_date<$3 AND d.end_date IS NOT NULL AND (a.state IS NOT NULL OR a.city IS NOT NULL) GROUP BY 1 ORDER BY 2 DESC LIMIT 100`, id, w.start.UTC(), w.end.UTC())
		if e == nil {
			defer rows.Close()
			for rows.Next() {
				var name string
				var n int
				if rows.Scan(&name, &n) == nil {
					data.Cities[name] = n
				}
			}
			rows.Close()
		}
	}
	if view == "footprint" {
		return data, nil
	}
	if len(list) > 150 {
		list = list[len(list)-150:]
	}
	var zones []privacyZone
	if c.on("privacy") {
		zones, _ = c.zones()
	}
	if view == "tracks" && len(selected) == 0 {
		for _, d := range list {
			data.Trips = append(data.Trips, atlasTrip{ID: d.id, Date: d.start.In(c.reportZone).Format("01-02 15:04"), KM: d.distance.Float64})
		}
		return data, nil
	}
	for i := 0; i < len(list); i += 8 {
		group := list[i:min(i+8, len(list))]
		if err := loadDriveTraces(ctx, db, group); err != nil {
			return data, err
		}
		for j := range group {
			d := &group[j]
			pts := clipSamples(d.route.series, zones)
			if len(selected) == 0 && len(pts) > 600 {
				// Decimate for the overview only. Carry gaps over skipped points.
				var short []tripPoint
				gap := false
				for i, p := range pts {
					gap = gap || p.Gap
					if i%((len(pts)+599)/600) == 0 || i == len(pts)-1 {
						p.Gap = gap
						short = append(short, p)
						gap = false
					}
				}
				pts = short
			}
			data.Trips = append(data.Trips, atlasTrip{ID: d.id, Date: d.start.In(c.reportZone).Format("01-02 15:04"), KM: d.distance.Float64, Points: pts})
			d.route = tripMap{}
		}
	}
	return data, nil
}

func trackLines(samples []tripPoint) [][][2]float64 {
	var lines [][][2]float64
	for _, p := range samples {
		if p.Gap || len(lines) == 0 {
			lines = append(lines, nil)
		}
		n := len(lines) - 1
		lines[n] = append(lines[n], [2]float64{p.Point[1], p.Point[0]})
	}
	return lines
}

func exportTrack(w http.ResponseWriter, format string, t atlasTrip) {
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=trip-%d.%s", t.ID, format))
	lines := trackLines(t.Points)
	if format == "geojson" {
		w.Header().Set("Content-Type", "application/geo+json")
		var paths [][][2]float64
		for _, l := range lines {
			if len(l) > 1 {
				paths = append(paths, l)
			}
		}
		if paths == nil {
			paths = [][][2]float64{}
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "MultiLineString", "coordinates": paths})
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	if format == "gpx" {
		fmt.Fprint(w, `<gpx version="1.1" creator="TeslaMate" xmlns="http://www.topografix.com/GPX/1/1"><trk>`)
		for _, line := range lines {
			fmt.Fprint(w, "<trkseg>")
			for _, p := range line {
				fmt.Fprintf(w, `<trkpt lon="%.6f" lat="%.6f"/>`, p[0], p[1])
			}
			fmt.Fprint(w, "</trkseg>")
		}
		fmt.Fprint(w, "</trk></gpx>")
		return
	}
	fmt.Fprint(w, `<kml xmlns="http://www.opengis.net/kml/2.2"><Placemark><MultiGeometry>`)
	for _, line := range lines {
		if len(line) < 2 {
			continue
		}
		fmt.Fprint(w, "<LineString><coordinates>")
		for _, p := range line {
			fmt.Fprintf(w, "%.6f,%.6f ", p[0], p[1])
		}
		fmt.Fprint(w, "</coordinates></LineString>")
	}
	fmt.Fprint(w, "</MultiGeometry></Placemark></kml>")
}

func (a *adminServer) atlasAPI(w http.ResponseWriter, r *http.Request, c config) {
	id, period, err := parsePeriod(r, c)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	format := r.URL.Query().Get("format")
	view := r.URL.Query().Get("view")
	var single map[int]bool
	if format != "" {
		trip, err := strconv.Atoi(r.URL.Query().Get("trip"))
		if !c.on("tracks") || err != nil || trip <= 0 || (format != "gpx" && format != "kml" && format != "geojson") {
			w.WriteHeader(403)
			return
		}
		view = "tracks"
		single = map[int]bool{trip: true}
	} else if !c.on(view) || (view != "heat" && view != "overlay" && view != "footprint" && view != "tracks") {
		http.Error(w, "地图分析已关闭", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	data, err := readAtlas(ctx, a.db, c, id, period, single, view)
	if err != nil {
		http.Error(w, "轨迹查询失败，请检查数据库或缩短日期范围", 400)
		return
	}
	if format != "" {
		if len(data.Trips) != 1 || len(data.Trips[0].Points) == 0 {
			http.NotFound(w, r)
			return
		}
		exportTrack(w, format, data.Trips[0])
		return
	}
	json.NewEncoder(w).Encode(data)
}

type linkInfo struct {
	Token, Expires string
	Live           bool
}

func (a *adminServer) linksAPI(w http.ResponseWriter, r *http.Request, c config) {
	if r.Method == "POST" {
		var req struct{ Token string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil || len(req.Token) < 43 || strings.Contains(req.Token, "/") {
			w.WriteHeader(400)
			return
		}
		err := c.store.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(tripMapsBucket)
			if b.Get([]byte(req.Token)) == nil {
				return fmt.Errorf("已失效")
			}
			if e := b.Delete([]byte(req.Token)); e != nil {
				return e
			}
			return tx.Bucket(extrasBucket).Put([]byte("revoked/"+req.Token), []byte{1})
		})
		if err != nil {
			http.Error(w, "链接已失效", 400)
			return
		}
		if pages := a.cfg.mapStyle.pages; pages != nil {
			pages.live.Delete(req.Token)
		}
		w.WriteHeader(204)
		return
	}
	list := []linkInfo{}
	err := c.store.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(tripMapsBucket).Cursor()
		for k, _ := cursor.Last(); k != nil; k, _ = cursor.Prev() {
			if len(k) < 17 {
				continue
			}
			exp, _ := strconv.ParseInt(string(k[:16]), 16, 64)
			if exp <= time.Now().Unix() {
				continue
			}
			entry := linkInfo{Token: string(k), Expires: time.Unix(exp, 0).In(c.reportZone).Format("2006-01-02 15:04")}
			if pages := a.cfg.mapStyle.pages; pages != nil {
				_, entry.Live = pages.live.Load(entry.Token)
			}
			list = append(list, entry)
		}
		return nil
	})
	if err != nil {
		w.WriteHeader(500)
		return
	}
	json.NewEncoder(w).Encode(list)
}
