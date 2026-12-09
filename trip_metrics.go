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
	err := db.QueryRowContext(ctx, `
SELECT a.battery_level, b.battery_level,
       d.start_rated_range_km, d.end_rated_range_km,
       d.distance * 3600 / NULLIF(extract(epoch FROM d.end_date - d.start_date), 0),
       d.speed_max
FROM drives d
LEFT JOIN positions a ON a.id = d.start_position_id
LEFT JOIN positions b ON b.id = d.end_position_id
WHERE d.car_id = $1
  AND d.end_date BETWEEN $2::timestamp - interval '15 seconds' AND $2::timestamp + interval '5 seconds'
  AND ($3::timestamp IS NULL OR d.start_date BETWEEN $3::timestamp - interval '45 seconds' AND $3::timestamp + interval '5 seconds')
  AND d.end_date > d.start_date
ORDER BY abs(extract(epoch FROM d.end_date - $2::timestamp)), d.id DESC
LIMIT 1`, carID, route.ended.UTC(), started).Scan(&from, &to, &startRange, &endRange, &average, &peak)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if from.Valid && to.Valid && from.V >= 0 && from.V <= 100 && to.V >= 0 && to.V <= 100 {
		m.start.battery, m.end.battery = &from.V, &to.V
	}
	if validTripMetric(startRange) && validTripMetric(endRange) {
		m.start.ratedRangeKM, m.end.ratedRangeKM = &startRange.Float64, &endRange.Float64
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

func tripMetricRows(m tripMetrics, r *tripMap, gpsDistance float64) []cardElement {
	battery, batteryDetail := "暂无数据", ""
	if from, to := m.start.battery, m.end.battery; from != nil && to != nil {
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

	ratedRange, rangeDetail := "暂无数据", ""
	if from, to := m.start.ratedRangeKM, m.end.ratedRangeKM; from != nil && to != nil {
		ratedRange = fmt.Sprintf("%.1f → %.1f km", *from, *to)
		switch delta := math.Round((*to-*from)*10) / 10; {
		case delta > 0:
			rangeDetail = fmt.Sprintf("增加 %.1f km", delta)
		case delta < 0:
			rangeDetail = fmt.Sprintf("减少 %.1f km", -delta)
		default:
			rangeDetail = "无变化"
		}
	}
	average, averageDetail := "暂无数据", ""
	duration := r.ended.Sub(r.started)
	if m.averageSpeed != nil {
		average = fmt.Sprintf("%.1f km/h", *m.averageSpeed)
	} else if !r.partial && r.gaps == 0 && gpsDistance > 0 && duration > 0 &&
		r.first != nil && r.last != nil && r.first.at.Sub(r.started) <= 3*driveGrace && r.ended.Sub(r.last.at) <= 3*driveGrace {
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
		metricRow(metricColumn("平均时速", average, averageDetail), metricColumn("最高时速", peak, peakDetail)),
	}
}
