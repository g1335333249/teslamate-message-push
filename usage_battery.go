package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"time"
)

type batteryUsage struct {
	firstAt, lastAt                      sql.NullTime
	first, last, min, max                sql.Null[int]
	usable                               sql.Null[int]
	firstRange, lastRange                sql.NullFloat64
	capacity                             sql.NullFloat64
	capacitySamples                      int
	full, previousFull, previousCapacity sql.NullFloat64
	baseline                             float64
	baselineSource                       string
	earlySamples                         int
	name                                 string
}

func readBatteryUsage(ctx context.Context, db *sql.DB, w reportWindow, selected map[int]bool) (map[int]batteryUsage, error) {
	rows, err := db.QueryContext(ctx, batteryUsageSQL, w.start.UTC(), w.end.UTC(), sqlIDs(selected))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make(map[int]batteryUsage)
	for rows.Next() {
		var id int
		var usage batteryUsage
		if err := rows.Scan(&id, &usage.firstAt, &usage.lastAt, &usage.first, &usage.last, &usage.min, &usage.max,
			&usage.usable, &usage.firstRange, &usage.lastRange, &usage.capacity, &usage.capacitySamples, &usage.full, &usage.name); err != nil {
			return nil, err
		}
		results[id] = usage
	}
	return results, rows.Err()
}

const capacitySamplesSQL = `
    SELECT s.efficiency * ch.rated_battery_range_km * 100.0 / NULLIF(ch.usable_battery_level,0) AS kwh, ch.rated_battery_range_km*100.0/NULLIF(ch.usable_battery_level,0) AS km
    FROM charging_processes cp
    JOIN LATERAL (
      SELECT rated_battery_range_km, usable_battery_level
      FROM charges
      WHERE charging_process_id = cp.id AND date <= cp.end_date
      ORDER BY date DESC, id DESC LIMIT 1
    ) ch ON true
    WHERE cp.car_id = s.id AND cp.charge_energy_added >= 14 AND s.efficiency > 0
      AND ch.usable_battery_level BETWEEN 20 AND 100 AND ch.rated_battery_range_km > 0
      AND ch.rated_battery_range_km <= 2000
`

const batteryUsageSQL = `
WITH selected AS (
  SELECT id, efficiency,name FROM cars
  WHERE $3::integer[] IS NULL OR id = ANY($3)
), samples AS (
  SELECT p.car_id, p.id, p.date, p.battery_level, p.usable_battery_level, p.rated_battery_range_km, 0 AS source
  FROM positions p JOIN selected s ON s.id = p.car_id
  WHERE p.date >= $1::timestamp AND p.date < $2::timestamp AND p.battery_level BETWEEN 0 AND 100
  UNION ALL
  SELECT cp.car_id, ch.id, ch.date, ch.battery_level, ch.usable_battery_level, ch.rated_battery_range_km, 1 AS source
  FROM charging_processes cp JOIN selected s ON s.id = cp.car_id
  JOIN charges ch ON ch.charging_process_id = cp.id
  WHERE cp.start_date < $2::timestamp AND (cp.end_date IS NULL OR cp.end_date >= $1::timestamp)
    AND ch.date >= $1::timestamp AND ch.date < $2::timestamp AND ch.battery_level BETWEEN 0 AND 100
), extrema AS (
  SELECT car_id, min(battery_level) AS min_soc, max(battery_level) AS max_soc
  FROM samples GROUP BY car_id
), first_sample AS (
  SELECT DISTINCT ON (car_id) car_id, date, battery_level, rated_battery_range_km
  FROM samples ORDER BY car_id, date, source, id
), last_sample AS (
  SELECT DISTINCT ON (car_id) car_id, date, battery_level, usable_battery_level, rated_battery_range_km
  FROM samples ORDER BY car_id, date DESC, source DESC, id DESC
)
SELECT s.id, f.date, l.date, f.battery_level, l.battery_level, e.min_soc, e.max_soc,
       CASE WHEN l.usable_battery_level BETWEEN 0 AND 100 THEN l.usable_battery_level END,
       CASE WHEN f.rated_battery_range_km BETWEEN 0 AND 2000 THEN f.rated_battery_range_km::double precision END,
       CASE WHEN l.rated_battery_range_km BETWEEN 0 AND 2000 THEN l.rated_battery_range_km::double precision END,
       estimate.kwh, estimate.samples,estimate.km,coalesce(s.name,'')
FROM selected s
LEFT JOIN extrema e ON e.car_id = s.id
LEFT JOIN first_sample f ON f.car_id = s.id
LEFT JOIN last_sample l ON l.car_id = s.id
LEFT JOIN LATERAL (
  SELECT CASE WHEN count(*) >= 3 THEN avg(session.kwh)::double precision END AS kwh,
         CASE WHEN count(*)>=3 THEN avg(session.km)::double precision END AS km, count(*)::integer AS samples
  FROM (
    ` + capacitySamplesSQL + `
    AND cp.end_date >= $2::timestamp - interval '90 days'
    AND cp.end_date < $2::timestamp
    ORDER BY cp.end_date DESC, cp.id DESC LIMIT 10
  ) session
) estimate ON true
ORDER BY s.id
`

func appendBatteryUsage(card *feishuCard, w reportWindow, b batteryUsage) bool {
	card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: "**电池概况**"})
	if b.last.Valid && b.lastAt.Valid {
		level := fmt.Sprintf("%d%%", b.last.V)
		details := []string{"末次采样 " + b.lastAt.Time.In(w.end.Location()).Format("01-02 15:04")}
		if b.first.Valid && b.firstAt.Valid && b.firstAt.Time.Before(b.lastAt.Time) {
			level = fmt.Sprintf("%d%% → %s", b.first.V, level)
			details = append(details, "首次采样 "+b.firstAt.Time.In(w.end.Location()).Format("01-02 15:04"))
		}
		if b.min.Valid && b.max.Valid && b.min.V != b.max.V {
			details = append(details, fmt.Sprintf("观测区间 %d%%–%d%%", b.min.V, b.max.V))
		}
		rangeKM := "暂无读数"
		var latest []string
		if b.lastRange.Valid {
			rangeKM = fmt.Sprintf("%.1f km", b.lastRange.Float64)
			if b.firstRange.Valid && b.firstAt.Valid && b.firstAt.Time.Before(b.lastAt.Time) {
				latest = append(latest, "较首次"+ratedRangeDelta(b.lastRange.Float64-b.firstRange.Float64))
			}
		}
		if b.usable.Valid {
			latest = append(latest, fmt.Sprintf("末次可用电量 %d%%", b.usable.V))
		}
		card.Elements = append(card.Elements, metricRow(
			metricColumn("仪表电量", level, strings.Join(details, "\n")),
			metricColumn("末次表显续航", rangeKM, strings.Join(latest, "\n")),
		))
	} else {
		card.Elements = append(card.Elements, cardNote("本期暂无电池采样。"))
	}
	if b.capacity.Valid && b.capacity.Float64 > 0 && !math.IsInf(b.capacity.Float64, 0) {
		capacity := metricColumn("估算可用容量", fmt.Sprintf("%.1f kWh", b.capacity.Float64), fmt.Sprintf("近 90 天 %d 次有效充电", b.capacitySamples))
		if b.full.Valid {
			detail := "按充电末次采样折算"
			if b.previousFull.Valid {
				detail = "较前 90 天 " + formatUsageDelta(b.full.Float64-b.previousFull.Float64, 1, " km")
			}
			card.Elements = append(card.Elements, metricRow(capacity, metricColumn("估算满电表显", fmt.Sprintf("%.1f km", b.full.Float64), detail)))
		} else {
			card.Elements = append(card.Elements, capacity.Elements...)
		}
		var changes []string
		if b.previousCapacity.Valid {
			changes = append(changes, "容量较前 90 天 "+formatUsageDelta(b.capacity.Float64-b.previousCapacity.Float64, 2, " kWh"))
		}
		if b.baseline > 0 {
			change := 100 * (1 - b.capacity.Float64/b.baseline)
			switch {
			case b.earlySamples > 0:
				changes = append(changes, fmt.Sprintf("早期观测基准 %.1f kWh（%d 次）· 容量变化 %s", b.baseline, b.earlySamples, formatUsageDelta(-change, 2, "%")))
			case change >= 0:
				changes = append(changes, fmt.Sprintf("新车基准 %.1f kWh（%s）· 估算衰减 %.2f%%", b.baseline, b.baselineSource, change))
			default:
				changes = append(changes, fmt.Sprintf("估值高于新车基准 %.1f kWh（%s），暂不判断衰减", b.baseline, b.baselineSource))
			}
		} else {
			changes = append(changes, "暂无新车容量或足够的早期充电记录，暂不计算变化率。")
		}
		if len(changes) > 0 {
			card.Elements = append(card.Elements, cardNote(strings.Join(changes, " · ")))
		}
		return true
	}
	if b.baseline > 0 {
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("新车基准 %.1f kWh（%s）", b.baseline, b.baselineSource)))
	}
	card.Elements = append(card.Elements, cardNote(fmt.Sprintf("可用容量暂无估算（近 90 天 %d 次有效充电，至少需要 3 次）。", b.capacitySamples)))
	return false
}

func readBatteryTrends(ctx context.Context, db *sql.DB, w reportWindow, cfg config) (map[int]batteryUsage, error) {
	recent, err := readBatteryUsage(ctx, db, w, cfg.carIDs)
	if err != nil {
		return nil, err
	}
	// Only the charging estimate is needed at this cutoff. Skip the SOC sample range.
	cutoff := w.end.UTC().AddDate(0, 0, -90)
	old, err := readBatteryUsage(ctx, db, reportWindow{start: cutoff, end: cutoff}, cfg.carIDs)
	if err != nil {
		log.Printf("previous battery estimate: %v", err)
	}
	for id, b := range recent {
		b.baseline = cfg.newCapacity[id]
		if b.baseline > 0 {
			b.baselineSource = "手动配置"
		}
		b.previousCapacity, b.previousFull = old[id].capacity, old[id].full
		recent[id] = b
	}
	fillBatteryBaselines(ctx, db, recent, cutoff)
	return recent, nil
}

// The per-car setting is optional. Check column visibility first so older
// schemas and restricted reporting roles do not generate failed SQL on every report.
func fillBatteryBaselines(ctx context.Context, db *sql.DB, vehicles map[int]batteryUsage, cutoff time.Time) {
	missing := make(map[int]bool)
	for id, b := range vehicles {
		if b.baseline == 0 {
			missing[id] = true
		}
	}
	if len(missing) == 0 {
		return
	}
	var available bool
	err := db.QueryRowContext(ctx, `
 SELECT count(*)=2 FROM information_schema.columns
 WHERE table_schema=current_schema() AND table_name='car_settings'
   AND column_name IN ('id','usable_kwh_new')`).Scan(&available)
	if err != nil {
		log.Printf("check TeslaMate battery settings: %v", err)
	}
	if available {
		err = loadBaselines(ctx, db, vehicles, missing, `
 SELECT c.id,cs.usable_kwh_new::double precision,0
 FROM cars c JOIN car_settings cs ON cs.id=c.settings_id
 WHERE c.id=ANY($1::integer[]) AND cs.usable_kwh_new>0`, sqlIDs(missing))
		if err != nil {
			log.Printf("read TeslaMate battery settings: %v", err)
		}
	}
	for id := range missing {
		if !vehicles[id].capacity.Valid {
			delete(missing, id)
		}
	}
	if len(missing) == 0 || ctx.Err() != nil {
		return
	}
	// Compare independent samples. A median limits the impact of a single
	// miscalibrated early reading, including on used vehicles.
	err = loadBaselines(ctx, db, vehicles, missing, `
 SELECT s.id, percentile_cont(0.5) WITHIN GROUP (ORDER BY first_sessions.kwh::double precision),count(*)
 FROM cars s CROSS JOIN LATERAL (
 `+capacitySamplesSQL+`
 AND cp.end_date < $2::timestamp
 ORDER BY cp.end_date,cp.id LIMIT 10
 ) first_sessions
 WHERE s.id=ANY($1::integer[])
 GROUP BY s.id HAVING count(*)>=3`, sqlIDs(missing), cutoff)
	if err != nil {
		log.Printf("read early battery estimates: %v", err)
	}
}

func loadBaselines(ctx context.Context, db *sql.DB, vehicles map[int]batteryUsage, missing map[int]bool, query string, args ...any) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, count int
		var value float64
		if err := rows.Scan(&id, &value, &count); err != nil {
			return err
		}
		if !missing[id] || !(value > 0) || math.IsInf(value, 0) {
			continue
		}
		b := vehicles[id]
		b.baseline, b.earlySamples = value, count
		if count == 0 {
			b.baselineSource = "TeslaMate 设置"
		}
		vehicles[id] = b
		delete(missing, id)
	}
	return rows.Err()
}

func appendBatteryQuery(ctx context.Context, card *feishuCard, db *sql.DB, cfg config, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w := reportWindow{start: now.AddDate(0, 0, -30), end: now}
	batteries, err := readBatteryTrends(ctx, db, w, cfg)
	if err != nil {
		return err
	}
	ids := make([]int, 0, len(batteries))
	for id := range batteries {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	if len(ids) == 0 {
		card.Elements = append(card.Elements, cardNote("未找到所选车辆。"))
		return nil
	}
	for _, id := range ids {
		b := batteries[id]
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(id, b.name) + " · 近 30 天")})
		appendBatteryUsage(card, w, b)
		h, err := readHealth(ctx, db, id, now)
		if err != nil {
			log.Printf("battery health: %v", err)
			card.Elements = append(card.Elements, cardNote("充电历史分析暂不可用。"))
		} else {
			h.append(card, b, now)
		}
	}
	card.Elements = append(card.Elements, cardNote("估算值受温度、采样和车辆效率影响，不能代替电池健康检测。"))
	return nil
}
