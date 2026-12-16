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
	if view != "calendar" && view != "parkingTimeline" && view != "energyCharts" && view != "batteryCharts" || !c.on(view) {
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
	if a.db != nil && (view == "energyCharts" || view == "calendar") {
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
