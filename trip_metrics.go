package main

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type tripReadings struct {
	battery                  *int
	ratedRangeKM, odometerKM *float64
}

type tripMetrics struct {
	driveID                int
	start, end             tripReadings
	startAt, endAt         time.Time
	averageSpeed, maxSpeed *float64
	maxFromDB              bool
	energy, distance       *float64
	environment            driveEnvironment
	bands                  rangeThresholds
	price                  float64
}

func (m tripMetrics) odometerAverage(duration time.Duration) *float64 {
	from, to := m.start.odometerKM, m.end.odometerKM
	if from == nil || to == nil || *to < *from || duration <= 0 {
		return nil
	}
	speed := (*to - *from) / duration.Hours()
	return &speed
}

func addDriveMetrics(ctx context.Context, db *sql.DB, carID int, route *tripMap, m *tripMetrics) error {
	var started any
	if !route.partial {
		started = route.started.UTC()
	}
	var from, to sql.Null[int]
	var startRange, endRange, average, peak sql.NullFloat64
	var startAt, endAt time.Time
	var energy, distance sql.NullFloat64
	err := db.QueryRowContext(ctx, `
SELECT d.id, a.battery_level, z.battery_level,
       d.start_rated_range_km, d.end_rated_range_km,
       d.distance * 3600 / NULLIF(extract(epoch FROM d.end_date - d.start_date), 0),
       d.speed_max, d.start_date, d.end_date, d.distance, `+completedDriveEnergySQL+`,
       d.inside_temp_avg,d.outside_temp_avg,d.ascent,d.descent
FROM drives d JOIN cars c ON c.id=d.car_id
CROSS JOIN (SELECT coalesce((SELECT preferred_range::text FROM settings LIMIT 1), 'rated') AS range_kind) b
LEFT JOIN positions a ON a.id = d.start_position_id
LEFT JOIN positions z ON z.id = d.end_position_id
WHERE d.car_id = $1
  AND d.end_date BETWEEN $2::timestamp - interval '15 seconds' AND $2::timestamp + interval '5 seconds'
  AND ($3::timestamp IS NULL OR d.start_date BETWEEN $3::timestamp - interval '45 seconds' AND $3::timestamp + interval '5 seconds')
  AND d.end_date > d.start_date
ORDER BY abs(extract(epoch FROM d.end_date - $2::timestamp)), d.id DESC
LIMIT 1`, carID, route.ended.UTC(), started).Scan(&m.driveID, &from, &to, &startRange, &endRange, &average, &peak, &startAt, &endAt, &distance, &energy, &m.environment.inside, &m.environment.outside, &m.environment.ascent, &m.environment.descent)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	m.startAt, m.endAt = startAt, endAt
	m.distance = rangeReading(distance)
	if energy.Valid && !math.IsNaN(energy.Float64) && !math.IsInf(energy.Float64, 0) {
		m.energy = &energy.Float64
	}
	if from.Valid && to.Valid && from.V >= 0 && from.V <= 100 && to.V >= 0 && to.V <= 100 {
		m.start.battery, m.end.battery = &from.V, &to.V
	}
	if validTripMetric(startRange) && validTripMetric(endRange) {
		m.start.ratedRangeKM, m.end.ratedRangeKM = &startRange.Float64, &endRange.Float64
	} else if m.start.ratedRangeKM == nil && m.end.ratedRangeKM == nil {
		m.start.ratedRangeKM, m.end.ratedRangeKM = rangeReading(startRange), rangeReading(endRange)
	}
	if validTripMetric(average) {
		m.averageSpeed = &average.Float64
	}
	if validTripMetric(peak) {
		m.maxSpeed, m.maxFromDB = &peak.Float64, true
	}
	return nil
}

func validTripMetric(metric sql.NullFloat64) bool {
	return metric.Valid && metric.Float64 >= 0 && !math.IsInf(metric.Float64, 0)
}

func rangeReading(reading sql.NullFloat64) *float64 {
	if validTripMetric(reading) {
		return &reading.Float64
	}
	return nil
}

func batteryChange(from, to *int) (string, string) {
	battery, batteryDetail := "暂无数据", ""
	if from != nil && to != nil {
		batteryDetail = fmt.Sprintf("%d%% → %d%%", *from, *to)
		points := *from - *to
		switch {
		case points > 0:
			battery = fmt.Sprintf("下降%d%%", points)
		case points < 0:
			battery = fmt.Sprintf("回升%d%%", -points)
		default:
			battery = "0%"
		}
	}
	return battery, batteryDetail
}

func ratedRangeChange(from, to *float64) (string, string) {
	switch {
	case from != nil && to != nil:
		if diff := math.Abs(*from - *to); diff > 0 && diff < 0.1-1e-9 {
			return fmt.Sprintf("%.2f → %.2f km", *from, *to), ratedRangeDelta(*to - *from)
		}
		return fmt.Sprintf("%.1f → %.1f km", *from, *to), ratedRangeDelta(*to - *from)
	case from != nil:
		return fmt.Sprintf("%.1f km", *from), "起始读数"
	case to != nil:
		return fmt.Sprintf("%.1f km", *to), "结束读数"
	default:
		return "暂无数据", ""
	}
}

func ratedRangeDelta(km float64) string {
	if km != 0 && math.Abs(km) < 0.1-1e-9 {
		direction := "增加"
		if km < 0 {
			direction = "减少"
		}
		if math.Abs(km) < 0.005 {
			return direction + "不足 0.01 km"
		}
		return fmt.Sprintf("%s %.2f km", direction, math.Abs(km))
	}
	switch delta := math.Round(km*10) / 10; {
	case delta > 0:
		return fmt.Sprintf("增加 %.1f km", delta)
	case delta < 0:
		return fmt.Sprintf("减少 %.1f km", -delta)
	default:
		return "无变化"
	}
}

type rangeThresholds [4]int

func parseRangeThresholds(raw string) (rangeThresholds, error) {
	if strings.TrimSpace(raw) == "" {
		return rangeThresholds{70, 80, 90, 100}, nil
	}
	var bands rangeThresholds
	fields := strings.Split(raw, ",")
	prev := 0
	for i, field := range fields {
		n, err := strconv.Atoi(strings.TrimSpace(field))
		if len(fields) != len(bands) || err != nil || n <= prev || n > 500 {
			return bands, fmt.Errorf("RANGE_ACHIEVEMENT_THRESHOLDS requires four increasing percentages, e.g. 70,80,90,100")
		}
		bands[i], prev = n, n
	}
	return bands, nil
}

func (bands rangeThresholds) format(rate float64) string {
	if bands[0] == 0 {
		bands = rangeThresholds{70, 80, 90, 100}
	}
	band := 0
	for _, limit := range bands {
		if rate >= float64(limit) {
			band++
		}
	}
	color := []string{"red", "orange", "yellow", "green", "green"}[band]
	icon := []string{"🔴", "🟠", "🟡", "🟢", "🟢"}[band]
	if band == 4 {
		icon = "🟢 优"
	}
	return fmt.Sprintf("%s <font color='%s'>**%.2f%%**</font>", icon, color, rate)
}

func (r *tripMap) hasCompleteGPS() bool {
	if r.partial || r.gaps != 0 || r.first == nil || r.last == nil || !r.ended.After(r.started) {
		return false
	}
	// Allow at most two average sampling intervals, capped at 5% of the trip.
	duration := r.ended.Sub(r.started)
	tolerance := max(3*driveGrace, min(30*time.Second, duration/20, 2*duration/time.Duration(max(1, len(r.legs)))))
	return r.first.at.Sub(r.started).Abs() <= tolerance && r.ended.Sub(r.last.at).Abs() <= tolerance
}

func rangeAchievementMetric(from, to *float64, gpsDistance float64, complete bool, bands rangeThresholds) cardElement {
	value, detail := "**暂无数据**", "缺少表显续航读数"
	switch {
	case !complete || gpsDistance <= 0:
		detail = "GPS 轨迹不足"
	case from == nil || to == nil:
	case *from <= *to:
		detail = "表显续航未减少"
	case *from-*to < 0.1-1e-9:
		detail = "续航缩减不足 0.1 km，暂不计算"
	default:
		rate := 100 * gpsDistance / (*from - *to)
		if !math.IsInf(rate, 0) && !math.IsNaN(rate) {
			value = bands.format(rate)
			detail = fmt.Sprintf("GPS 里程 %.2f km · 表显减少 %.1f km", gpsDistance, *from-*to)
		}
	}
	return cardElement{Tag: "markdown", Content: "续航达成率　" + value + "\n<font color='grey'>" + detail + "</font>"}
}

type driveEnvironment struct {
	inside, outside, ascent, descent sql.NullFloat64
}

func (e driveEnvironment) line() string {
	var parts []string
	for _, field := range []struct {
		value  sql.NullFloat64
		format string
	}{
		{e.inside, "车内 %.1f°C"}, {e.outside, "车外 %.1f°C"}, {e.ascent, "爬升 %.0f m"}, {e.descent, "下降 %.0f m"},
	} {
		if field.value.Valid {
			parts = append(parts, fmt.Sprintf(field.format, field.value.Float64))
		}
	}
	return strings.Join(parts, " · ")
}

func (r tripMap) measuredEnergy() *float64 {
	var wh, seconds float64
	for _, leg := range r.legs {
		wh += leg.wh
		seconds += leg.measuredSeconds
	}
	if !r.hasCompleteGPS() || seconds < 0.9*r.ended.Sub(r.started).Seconds() {
		return nil
	}
	kwh := wh / 1000
	return &kwh
}

func tripMetricRows(m tripMetrics, r *tripMap, gpsDistance float64) []cardElement {
	battery, batteryDetail := batteryChange(m.start.battery, m.end.battery)
	ratedRange, rangeDetail := ratedRangeChange(m.start.ratedRangeKM, m.end.ratedRangeKM)
	average, averageDetail := "暂无数据", ""
	duration := r.ended.Sub(r.started)
	hasCompleteGPS := r.hasCompleteGPS()
	if m.averageSpeed != nil {
		average = fmt.Sprintf("%.1f km/h", *m.averageSpeed)
	} else if hasCompleteGPS && gpsDistance > 0 {
		average = fmt.Sprintf("%.1f km/h", gpsDistance/duration.Hours())
		averageDetail = "GPS 估算"
	}
	peak, peakDetail := "暂无数据", ""
	if m.maxSpeed != nil {
		peak = fmt.Sprintf("%.0f km/h", *m.maxSpeed)
		if !m.maxFromDB {
			peakDetail = "MQTT 观测"
		}
	}

	rows := []cardElement{
		metricRow(metricColumn("本次耗电", battery, batteryDetail), metricColumn("表显续航", ratedRange, rangeDetail)),
		rangeAchievementMetric(m.start.ratedRangeKM, m.end.ratedRangeKM, gpsDistance, hasCompleteGPS, m.bands),
		metricRow(metricColumn("平均时速", average, averageDetail), metricColumn("最高时速", peak, peakDetail)),
	}

	energy := m.energy
	km := gpsDistance
	if energy == nil {
		energy = r.measuredEnergy()
	} else if m.distance != nil {
		km = *m.distance
	}
	if energy != nil {
		detail, average := "", "暂无数据"
		if m.price > 0 && *energy >= 0 {
			detail = fmt.Sprintf("估算电费 %.2f", *energy*m.price)
		}
		if km > 0 {
			average = fmt.Sprintf("%.0f Wh/km", *energy*1000/km)
		}
		rows = append(rows, metricRow(metricColumn("估算净耗电", fmt.Sprintf("%.2f kWh", *energy), detail), metricColumn("平均能耗", average, "")))
	}
	if line := m.environment.line(); line != "" {
		rows = append(rows, cardNote(line))
	}
	return rows
}

func enrichDrive(ctx context.Context, db *sql.DB, id int, r *tripMap, m *tripMetrics) error {
	for _, delay := range []time.Duration{0, time.Second, 2 * time.Second} {
		if delay != 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		if err := addDriveMetrics(ctx, db, id, r, m); err != nil {
			return err
		}
		if m.driveID == 0 {
			continue
		}
		if !r.hasCompleteGPS() || len(r.legs) == 0 {
			ds := []historicalDrive{{id: m.driveID, carID: id, start: m.startAt, end: m.endAt}}
			if err := loadDriveTraces(ctx, db, ds); err != nil {
				return err
			}
			if trace := ds[0].route; trace.hasCompleteGPS() && len(trace.legs) > 0 {
				trace.carID, trace.live = id, r.live
				*r = trace
				if r.live != nil {
					r.live.close(trace)
				}
			}
		}
		r.comparison = compareDrive(ctx, db, id, m)
		if r.live != nil {
			r.live.saveComparison(r.comparison)
		}
		return nil
	}
	return nil
}
