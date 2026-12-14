package main

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"
)

type tripReadings struct {
	battery                  *int
	ratedRangeKM, odometerKM *float64
}

type tripMetrics struct {
	start, end             tripReadings
	startAt, endAt         time.Time
	averageSpeed, maxSpeed *float64
	maxFromDB              bool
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
	err := db.QueryRowContext(ctx, `
SELECT a.battery_level, b.battery_level,
       d.start_rated_range_km, d.end_rated_range_km,
       d.distance * 3600 / NULLIF(extract(epoch FROM d.end_date - d.start_date), 0),
       d.speed_max, d.start_date, d.end_date
FROM drives d
LEFT JOIN positions a ON a.id = d.start_position_id
LEFT JOIN positions b ON b.id = d.end_position_id
WHERE d.car_id = $1
  AND d.end_date BETWEEN $2::timestamp - interval '15 seconds' AND $2::timestamp + interval '5 seconds'
  AND ($3::timestamp IS NULL OR d.start_date BETWEEN $3::timestamp - interval '45 seconds' AND $3::timestamp + interval '5 seconds')
  AND d.end_date > d.start_date
ORDER BY abs(extract(epoch FROM d.end_date - $2::timestamp)), d.id DESC
LIMIT 1`, carID, route.ended.UTC(), started).Scan(&from, &to, &startRange, &endRange, &average, &peak, &startAt, &endAt)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	m.startAt, m.endAt = startAt, endAt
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
	switch delta := math.Round(km*10) / 10; {
	case delta > 0:
		return fmt.Sprintf("增加 %.1f km", delta)
	case delta < 0:
		return fmt.Sprintf("减少 %.1f km", -delta)
	default:
		return "无变化"
	}
}

func (r *tripMap) hasCompleteGPS() bool {
	return !r.partial && r.gaps == 0 && r.ended.After(r.started) &&
		r.first != nil && r.last != nil && r.first.at.Sub(r.started) <= 3*driveGrace && r.ended.Sub(r.last.at) <= 3*driveGrace
}

func rangeAchievementMetric(from, to *float64, gpsDistance float64, hasCompleteGPS bool) cardElement {
	achievement, detail := "暂无数据", "GPS 里程 ÷ 表显续航缩减量"
	if hasCompleteGPS && gpsDistance > 0 && from != nil && to != nil && *from > *to {
		rate := 100 * (gpsDistance / (*from - *to))
		if !math.IsInf(rate, 0) {
			achievement = fmt.Sprintf("%.2f%%", rate)
			detail = fmt.Sprintf("GPS 里程 %.2f km ÷ 表显续航缩减量", gpsDistance)
		}
	}
	return metricText("续航达成率", achievement, detail)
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

	return []cardElement{
		metricRow(metricColumn("本次耗电", battery, batteryDetail), metricColumn("表显续航", ratedRange, rangeDetail)),
		rangeAchievementMetric(m.start.ratedRangeKM, m.end.ratedRangeKM, gpsDistance, hasCompleteGPS),
		metricRow(metricColumn("平均时速", average, averageDetail), metricColumn("最高时速", peak, peakDetail)),
	}
}
