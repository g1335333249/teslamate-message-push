package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

type daySummary struct {
	Day                     string
	Drives, Sentry, Standby int
	KM, KWh, Minutes        float64
	Missing                 int
}

type parkingEntry struct {
	Start, End  time.Time
	Minutes, On int
	Loss        *int
}

func (a *adminServer) dashboard(w http.ResponseWriter, r *http.Request, c config) {
	id, period, err := parsePeriod(r, c)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if r.URL.Query().Get("view") == "chargingPlace" {
		if !c.on("mobile") || !showChargePlace(c) {
			w.WriteHeader(403)
			return
		}
		place := chargePlaceAt(ctx, a.db, c, id, time.Time{})
		if !showChargePlace(c.current()) {
			w.WriteHeader(403)
			return
		}
		json.NewEncoder(w).Encode(place)
		return
	}
	if raw := r.URL.Query().Get("curve"); raw != "" {
		session, e := strconv.Atoi(raw)
		if !c.on("chargeCharts") || !c.on("mobile") || a.db == nil || e != nil || session < 0 {
			w.WriteHeader(400)
			return
		}
		trace, e := loadChargeTrace(ctx, a.db, id, session, c.reportZone)
		if e != nil {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(trace)
		return
	}
	if raw := r.URL.Query().Get("session"); raw != "" {
		session, e := strconv.Atoi(raw)
		if !c.on("chargeCharts") || e != nil || a.db == nil {
			w.WriteHeader(400)
			return
		}
		var s chargeSummary
		if a.db.QueryRowContext(ctx, "SELECT start_date,end_date FROM charging_processes WHERE id=$1 AND car_id=$2 AND end_date IS NOT NULL", session, id).Scan(&s.start, &s.end) != nil {
			w.WriteHeader(404)
			return
		}
		s.id = session
		analyzeCharge(ctx, a.db, &s, c)
		if s.analysis == nil || s.analysis.curve == nil {
			json.NewEncoder(w).Encode([]int{})
			return
		}
		json.NewEncoder(w).Encode(s.analysis.curve)
		return
	}
	view := r.URL.Query().Get("view")
	if view == "tireTrend" && c.on(view) {
		records, e := extras[trendReading](c.store, carPrefix("tyres", id))
		if e != nil {
			w.WriteHeader(500)
			return
		}
		data := []trendReading{}
		for _, v := range records {
			if v.Raw[0] > 0 && !v.At.Before(period.start) && v.At.Before(period.end) {
				data = append(data, v)
			}
		}
		json.NewEncoder(w).Encode(data)
		return
	}
	if view != "calendar" && view != "parkingTimeline" && view != "energyCharts" && view != "batteryCharts" && view != "recordsMobile" || !c.on(view) {
		http.Error(w, "此视图已关闭", 400)
		return
	}
	days := []daySummary{}
	indices := map[string]int{}
	for d := period.start; d.Before(period.end); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		indices[k] = len(days)
		days = append(days, daySummary{Day: k})
	}
	var drains []struct {
		At, Kind string
		Loss     int
	}
	if view == "parkingTimeline" {
		err = c.store.db.View(func(tx *bolt.Tx) error {
			for i, bucket := range [][]byte{sentryBucket, standbyBucket} {
				cur := tx.Bucket(bucket).Cursor()
				for key, val := cur.Seek(sentryKey(period.start, 0)); key != nil; key, val = cur.Next() {
					at := time.Unix(0, int64(binary.BigEndian.Uint64(key)^(1<<63))).In(c.reportZone)
					if !at.Before(period.end) {
						break
					}
					if int(binary.BigEndian.Uint64(key[8:])) != id {
						continue
					}
					loss := int(val[0])
					d := &days[indices[at.Format(time.DateOnly)]]
					if i == 0 {
						d.Sentry += loss
					} else {
						d.Standby += loss
					}
					drains = append(drains, struct {
						At, Kind string
						Loss     int
					}{at.Format("01-02 15:04"), []string{"哨兵", "待机"}[i], loss})
				}
			}
			return nil
		})
		if err != nil {
			w.WriteHeader(500)
			return
		}
	}
	result := map[string]any{"days": days, "drains": drains, "db": a.db != nil}
	if view == "parkingTimeline" {
		parked, _ := extras[parkingEntry](c.store, carPrefix("parking", id))
		var timeline []parkingEntry
		for _, p := range parked {
			if !p.End.Before(period.start) && p.End.Before(period.end) {
				timeline = append(timeline, p)
			}
		}
		result["parking"] = timeline
	}
	if a.db != nil && (view == "energyCharts" || view == "calendar" || view == "recordsMobile") {
		data, err := readSamples(ctx, a.db, period, map[int]bool{id: true}, false, false)
		if err != nil {
			http.Error(w, "行程数据暂不可用", 400)
			return
		}
		for _, s := range data[id] {
			i, ok := indices[s.start.In(c.reportZone).Format(time.DateOnly)]
			if !ok {
				continue
			}
			d := &days[i]
			d.Drives++
			d.KM += s.distance.Float64
			d.Minutes += s.end.Sub(s.start).Minutes()
			if s.energy.Valid {
				d.KWh += s.energy.Float64
			} else {
				d.Missing++
			}
		}
		if view == "recordsMobile" {
			prior := period.start.AddDate(0, 0, -len(days))
			var previous, longest, paired, all, hours float64
			var best, peak *float64
			err = a.db.QueryRowContext(ctx, `SELECT coalesce(sum(distance) FILTER(WHERE d.start_date>=$2 AND d.start_date<$3),0),coalesce(max(distance),0),coalesce(sum(distance),0),coalesce(sum(extract(epoch from d.end_date-d.start_date))/3600,0), min((`+completedDriveEnergySQL+`)*1000/nullif(distance,0)) filter(where d.distance>=5 and (`+completedDriveEnergySQL+`)>0)
 FROM drives d JOIN cars c ON c.id=d.car_id CROSS JOIN (SELECT coalesce((SELECT preferred_range::text FROM settings LIMIT 1),'rated') AS range_kind) b WHERE d.car_id=$1 AND d.end_date>d.start_date`, id, prior.UTC(), period.start.UTC()).Scan(&previous, &longest, &all, &hours, &best)
			if err == nil {
				result["previous"] = previous
				result["longest"] = longest
				result["totalKM"] = all
				result["hours"] = hours
				result["best"] = best
			}
			if a.db.QueryRowContext(ctx, "SELECT max(charger_power) FROM charges ch JOIN charging_processes cp ON cp.id=ch.charging_process_id WHERE cp.car_id=$1", id).Scan(&peak) == nil {
				result["peak"] = peak
			}
			if c.on("footprint") && !c.on("privacy") {
				// Compare each arrival to the first recorded departure with a known fix.
				var city string
				var lat, lon float64
				if a.db.QueryRowContext(ctx, `SELECT p.latitude,p.longitude FROM drives d JOIN positions p ON p.id=d.start_position_id WHERE d.car_id=$1 AND d.end_date IS NOT NULL AND p.latitude IS NOT NULL AND p.longitude IS NOT NULL ORDER BY d.start_date LIMIT 1`, id).Scan(&lat, &lon) == nil {
					var dist float64
					if a.db.QueryRowContext(ctx, `SELECT a.city,6371*acos(least(1.0,greatest(-1.0,sin(radians($2::float8))*sin(radians(p.latitude))+cos(radians($2::float8))*cos(radians(p.latitude))*cos(radians(p.longitude-$3::float8))))) AS km FROM drives d JOIN positions p ON p.id=d.end_position_id JOIN addresses a ON a.id=d.end_address_id WHERE d.car_id=$1 AND a.city<>'' AND d.end_date IS NOT NULL AND p.latitude IS NOT NULL AND p.longitude IS NOT NULL ORDER BY km DESC LIMIT 1`, id, lat, lon).Scan(&city, &dist) == nil {
						result["farthest"] = fmt.Sprintf("%s · %.0f km", city, dist)
					}
				}
			}
			var loss float64
			for _, s := range data[id] {
				if !s.start.Before(period.start) && s.dropKM >= .1 && s.distance.Valid {
					paired += s.distance.Float64
					loss += s.dropKM
				}
			}
			if loss > 0 {
				result["odometerRatio"] = 100 * paired / loss
			}
		}
		if view == "energyCharts" {
			type month struct{ KM, KWh, Drop, Paired float64 }
			groups := map[string]*month{}
			for _, s := range data[id] {
				if s.start.Before(period.start) || !s.distance.Valid || s.distance.Float64 <= 0 {
					continue
				}
				key := s.start.In(c.reportZone).Format("2006-01")
				if groups[key] == nil {
					groups[key] = &month{}
				}
				m := groups[key]
				if s.energy.Valid {
					m.KM += s.distance.Float64
					m.KWh += s.energy.Float64
				}
				if s.dropKM >= .1 {
					m.Drop += s.dropKM
					m.Paired += s.distance.Float64
				}
			}
			result["byMonth"] = groups
		}
		if c.on("temperature") {
			result["temperature"] = bandsText(data[id], true)
		}
		if c.on("speedBands") {
			result["speed"] = bandsText(data[id], false)
		}
		if c.on("journeys") {
			result["journeys"] = combinedJourneys(data[id], c.minutes("mergeMinutes"), c.reportZone)
		}
	}
	if a.db != nil && view == "batteryCharts" {
		cutoff := minTime(time.Now().In(c.reportZone), period.end)
		if h, e := readHealth(ctx, a.db, id, cutoff); e == nil {
			result["battery"] = h
			c.carIDs = map[int]bool{id: true}
			if trends, e := readBatteryTrends(ctx, a.db, reportWindow{start: period.start, end: cutoff}, c); e == nil {
				b := trends[id]
				if c.on("batteryLab") {
					result["lab"] = labSummary(ctx, a.db, id, reportWindow{start: period.start, end: cutoff}, b)
				}
				if b.capacity.Valid {
					result["capacity"] = b.capacity.Float64
				}
				if b.full.Valid {
					result["full"] = b.full.Float64
				}
				if b.baseline > 0 && b.earlySamples == 0 {
					result["baseline"] = b.baseline
				}
			}
			var months []string
			for i := -11; i <= 0; i++ {
				months = append(months, midnight(cutoff).AddDate(0, i, 1-cutoff.Day()).Format("2006-01"))
			}
			result["months"] = months
		}
	}
	json.NewEncoder(w).Encode(result)
}

func saveParking(c config, id int, s parkingSession, level *int, now time.Time) {
	if !c.on("parkingTimeline") || c.store == nil || s.Start.IsZero() || now.Sub(s.Start) < time.Minute {
		return
	}
	on := s.Sentry
	if s.On {
		on += now.Sub(s.ModeAt)
	}
	row := parkingEntry{Start: s.Start.In(c.reportZone), End: now.In(c.reportZone), On: int(on.Minutes()), Minutes: int(now.Sub(s.Start).Minutes())}
	if s.Battery != nil && level != nil {
		drop := *s.Battery - *level
		row.Loss = &drop
	}
	_ = putExtra(c.store, carPrefix("parking", id)+fmt.Sprint(s.Start.Unix()), row)
}
