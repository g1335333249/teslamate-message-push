package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"strings"
	"time"
)

type costSettings struct{ electric, liters, fuel float64 }

func (p costSettings) estimate(row vehicleUsage) string {
	if p.electric <= 0 || row.drives == 0 || row.energyDrives != row.drives || row.drivingKWh < 0 {
		return ""
	}
	amount := row.drivingKWh * p.electric
	line := fmt.Sprintf("估算行驶电费 %.2f", amount)
	if row.distanceKM > 0 && row.distanceDrives == row.drives {
		line += fmt.Sprintf(" · %.3f/km", amount/row.distanceKM)
		if p.fuel > 0 && p.liters > 0 {
			fuel := p.fuel * p.liters * row.distanceKM / 100
			line += fmt.Sprintf("\n同里程燃油约 %.2f · 费用差 %+.2f（油费减电费）", fuel, fuel-amount)
		}
	}
	return line
}

type driveSample struct {
	historicalDrive
	gps, drop float64
}

const sampleSQL = `
SELECT d.id,d.car_id,d.start_date,d.end_date,d.distance,` + completedDriveEnergySQL + `,
 d.start_address_id,d.end_address_id,d.start_geofence_id,d.end_geofence_id,d.outside_temp_avg,
 d.start_rated_range_km-d.end_rated_range_km
FROM drives d JOIN cars c ON c.id=d.car_id
CROSS JOIN (SELECT coalesce((SELECT preferred_range::text FROM settings LIMIT 1),'rated') AS range_kind) b
WHERE d.start_date<$2::timestamp AND d.end_date>$1::timestamp AND d.end_date>d.start_date
 AND ($3::int[] IS NULL OR d.car_id=ANY($3))
ORDER BY d.end_date,d.id`

func readSamples(ctx context.Context, db *sql.DB, w reportWindow, selected map[int]bool, withGPS, places bool) (map[int][]driveSample, error) {
	defer timedQuery(time.Now())
	rows, err := db.QueryContext(ctx, sampleSQL, w.start.UTC(), w.end.UTC(), sqlIDs(selected))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var drives []historicalDrive
	var drops []sql.NullFloat64
	for rows.Next() {
		var d historicalDrive
		var delta sql.NullFloat64
		if err := rows.Scan(&d.id, &d.carID, &d.start, &d.end, &d.distance, &d.energy, &d.startAddress, &d.endAddress, &d.startGeofence, &d.endGeofence, &d.environment.outside, &delta); err != nil {
			return nil, err
		}
		drives = append(drives, d)
		drops = append(drops, delta)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if places {
		loadDrivePlaceNames(ctx, db, drives)
	}
	out := make(map[int][]driveSample)
	// Bound memory even for annual reports. Discard traces immediately after aggregation.
	for start := 0; start < len(drives); start += 24 {
		batch := drives[start:min(len(drives), start+24)]
		if withGPS {
			if err := loadDriveTraces(ctx, db, batch); err != nil {
				// Keep the non-GPS statistics and disclose actual coverage in the card.
				log.Printf("report GPS coverage incomplete after %d of %d drives: %v", start, len(drives), err)
				withGPS = false
			}
		}
		for i := range batch {
			d := &batch[i]
			drop := drops[start+i]
			if validTripMetric(drop) {
				d.dropKM = drop.Float64
			}
			var km, delta float64
			if validTripMetric(drop) && drop.Float64 >= 0.1 && d.route.hasCompleteGPS() {
				for _, leg := range d.route.legs {
					km += leg.km
				}
				if km > 0 {
					delta = drop.Float64
				}
			}
			d.route = tripMap{}
			out[d.carID] = append(out[d.carID], driveSample{*d, km, delta})
		}
	}
	return out, nil
}

type driveTotals struct {
	km, pairedKM, pairedEnergy, gps, drop float64
	covered                               int
}

func (t *driveTotals) add(d driveSample, start, end time.Time) {
	overlap := minTime(end, d.end).Sub(laterTime(start, d.start))
	if overlap <= 0 || !d.end.After(d.start) {
		return
	}
	part := float64(overlap) / float64(d.end.Sub(d.start))
	if validTripMetric(d.distance) {
		km := d.distance.Float64 * part
		t.km += km
		if km > 0 && d.energy.Valid && !math.IsNaN(d.energy.Float64) && !math.IsInf(d.energy.Float64, 0) {
			t.pairedKM += km
			t.pairedEnergy += d.energy.Float64 * part
		}
	}
	if d.drop > 0 && d.gps > 0 {
		t.covered++
		t.gps += d.gps * part
		t.drop += d.drop * part
	}
}
func laterTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func sparkline(values []float64) string {
	var peak float64
	for _, v := range values {
		if !math.IsNaN(v) {
			peak = max(peak, math.Abs(v))
		}
	}
	var s strings.Builder
	bars := []rune("▁▂▃▄▅▆▇█")
	for _, v := range values {
		if math.IsNaN(v) {
			s.WriteRune('·')
			continue
		}
		if v < 0 {
			s.WriteRune('↓')
			continue
		}
		index := 0
		if peak > 0 {
			index = int(math.Round(7 * v / peak))
		}
		s.WriteRune(bars[index])
	}
	return s.String()
}

func trend(samples []driveSample, w reportWindow) cardElement {
	var distances, energy []float64
	unit := "日"
	for day := w.start; day.Before(w.end); {
		next := day.AddDate(0, 0, 1)
		if w.kind == yearly {
			next = day.AddDate(0, 1, 0)
			unit = "月"
		}
		var t driveTotals
		for _, d := range samples {
			t.add(d, day, minTime(next, w.end))
		}
		km, wh := math.NaN(), math.NaN()
		if t.km > 0 {
			km = t.km
		}
		if t.pairedKM > 0 {
			wh = t.pairedEnergy * 1000 / t.pairedKM
		}
		distances = append(distances, km)
		energy = append(energy, wh)
		day = next
	}
	return cardElement{Tag: "markdown", Content: fmt.Sprintf("**按%s趋势**　%s → %s\n里程　%s\n能耗　%s\n<font color='grey'>每行独立缩放，· 表示无数据，↓ 表示净回收</font>", unit, w.start.Format("01-02"), w.end.Add(-time.Nanosecond).Format("01-02"), sparkline(distances), sparkline(energy))}
}

func appendEnergyQuery(ctx context.Context, card *feishuCard, db *sql.DB, selected map[int]bool, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w := reportWindow{start: midnight(now).AddDate(0, 0, -29), end: now}
	samples, err := readSamples(ctx, db, w, selected, false, false)
	if err != nil {
		return err
	}
	for _, days := range []int{7, 30} {
		w.start = midnight(now).AddDate(0, 0, 1-days)
		rows, err := readVehicleUsage(ctx, db, w, selected)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			card.Elements = append(card.Elements, cardNote("未找到所选车辆。"))
			break
		}
		for _, row := range rows {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(fmt.Sprintf("%s · 近 %d 天", displayCar(row.id, row.name), days))})
			if row.drives == 0 {
				card.Elements = append(card.Elements, cardNote("暂无行驶记录。"))
				continue
			}
			card.Elements = append(card.Elements, usageDrivingMetrics(row), trend(samples[row.id], w))
		}
	}
	card.Elements = append(card.Elements, cardNote("趋势仅统计已结束行程，能耗单位 Wh/km。"))
	return nil
}

func driveInsights(samples []driveSample, w reportWindow, row vehicleUsage, bands rangeThresholds) []cardElement {
	if row.drives == 0 {
		return nil
	}
	var totals driveTotals
	for _, d := range samples {
		totals.add(d, w.start, w.end)
	}
	var out []cardElement
	if totals.drop > 0 {
		out = append(out, cardElement{Tag: "markdown", Content: fmt.Sprintf("续航达成率　%s\n<font color='grey'>GPS %.2f km / 表显减少 %.2f km · 覆盖 %d/%d 段</font>", bands.format(totals.gps*100/totals.drop), totals.gps, totals.drop, totals.covered, row.drives)})
	} else {
		out = append(out, cardNote("续航达成率暂无可用轨迹或续航读数。"))
	}
	if w.kind == daily || len(samples) == 0 {
		return out
	}
	out = append(out, trend(samples, w))
	type routeKey struct{ from, to string }
	routes := map[routeKey][]driveSample{}
	destinations := map[string]int{}
	var popular routeKey
	var frequent string
	var longest driveSample
	for _, d := range samples {
		if d.start.Before(w.start) || d.end.After(w.end) {
			continue
		}
		if validTripMetric(d.distance) && d.distance.Float64 > longest.distance.Float64 {
			longest = d
		}
		if d.destination == "" {
			continue
		}
		destinations[d.destination]++
		if destinations[d.destination] > destinations[frequent] {
			frequent = d.destination
		}
		if d.origin == "" {
			continue
		}
		key := routeKey{d.origin, d.destination}
		routes[key] = append(routes[key], d)
		if len(routes[key]) > len(routes[popular]) {
			popular = key
		}
	}
	if list := routes[popular]; len(list) >= 2 {
		line := fmt.Sprintf("常走路线 · %s → %s（%d 次）", popular.from, popular.to, len(list))
		for _, sample := range []driveSample{list[0], list[len(list)-1]} {
			line += "\n" + sample.start.In(w.end.Location()).Format("01-02 15:04") + " · " + durationLabel(sample.end.Sub(sample.start))
			if sample.energy.Valid {
				line += fmt.Sprintf(" · %.2f kWh", sample.energy.Float64)
			}
			if sample.drop > 0 {
				line += fmt.Sprintf(" · 达成率 %.2f%%", sample.gps*100/sample.drop)
			}
		}
		out = append(out, cardElement{Tag: "div", Text: plain(line)})
	}
	if w.kind == yearly {
		if longest.distance.Valid {
			out = append(out, cardNote(fmt.Sprintf("最长行程 · %s · %.2f km · %s", longest.start.In(w.end.Location()).Format("01-02"), longest.distance.Float64, durationLabel(longest.end.Sub(longest.start)))))
		}
		if frequent != "" {
			out = append(out, cardElement{Tag: "div", Text: plain(fmt.Sprintf("最常到达 · %s · %d 次", frequent, destinations[frequent]))})
		}
	}
	return out
}
