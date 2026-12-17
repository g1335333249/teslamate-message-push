package main

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"
)

type batteryHealth struct {
	Added, Fast float64
	Monthly     [12]*float64
}

func readHealth(ctx context.Context, db *sql.DB, id int, now time.Time) (batteryHealth, error) {
	var h batteryHealth
	err := db.QueryRowContext(ctx, `SELECT coalesce(sum(cp.charge_energy_added),0),
 coalesce(sum(cp.charge_energy_added) FILTER (WHERE EXISTS(SELECT 1 FROM charges ch
 WHERE ch.charging_process_id=cp.id AND ch.fast_charger_present AND ch.charger_power>0)),0)
 FROM charging_processes cp WHERE cp.car_id=$1 AND cp.end_date<$2 AND cp.charge_energy_added>0`, id, now.UTC()).Scan(&h.Added, &h.Fast)
	if err != nil {
		return h, err
	}
	month := midnight(now).AddDate(0, 0, 1-now.Day())
	rows, err := db.QueryContext(ctx, `SELECT cp.end_date,s.efficiency*ch.rated_battery_range_km*100.0/NULLIF(ch.usable_battery_level,0)
 FROM cars s JOIN charging_processes cp ON cp.car_id=s.id
 JOIN LATERAL(SELECT rated_battery_range_km,usable_battery_level FROM charges WHERE charging_process_id=cp.id AND date<=cp.end_date ORDER BY date DESC,id DESC LIMIT 1) ch ON true
 WHERE s.id=$1 AND cp.end_date >= $2 AND cp.end_date<$3 AND s.efficiency>0 AND cp.charge_energy_added>=14
 AND ch.usable_battery_level BETWEEN 20 AND 100 AND ch.rated_battery_range_km>0 AND ch.rated_battery_range_km<=2000 ORDER BY cp.end_date DESC`, id, month.AddDate(0, -11, 0).UTC(), now.UTC())
	if err != nil {
		return h, err
	}
	defer rows.Close()
	var count [12]int
	var sum [12]float64
	for rows.Next() {
		var date time.Time
		var value float64
		if err = rows.Scan(&date, &value); err != nil {
			return h, err
		}
		date = date.In(now.Location())
		i := 11 - (now.Year()-date.Year())*12 - int(now.Month()) + int(date.Month())
		if i >= 0 && i < 12 && count[i] < 10 && value > 0 && !math.IsInf(value, 0) {
			sum[i] += value
			count[i]++
		}
	}
	for i, n := range count {
		if n >= 3 {
			avg := sum[i] / float64(n)
			h.Monthly[i] = &avg
		}
	}
	return h, rows.Err()
}
func (h batteryHealth) append(card *feishuCard, b batteryUsage, now time.Time) {
	if b.capacity.Valid && b.baseline > 0 && b.earlySamples == 0 && b.capacity.Float64 <= b.baseline {
		card.Elements = append(card.Elements, metricRow(metricColumn("估算健康度", fmt.Sprintf("%.2f%%", 100*b.capacity.Float64/b.baseline), "相对新车基准"), metricColumn("估算容量损失", fmt.Sprintf("%.2f kWh", b.baseline-b.capacity.Float64), "")))
	}
	if h.Added > 0 {
		cycle := "暂无基准"
		ref := b.baseline
		if ref <= 0 && b.capacity.Valid {
			ref = b.capacity.Float64
		}
		if ref > 0 {
			cycle = fmt.Sprintf("%.1f 次", h.Added/ref)
		}
		card.Elements = append(card.Elements, metricRow(metricColumn("累计充入", fmt.Sprintf("%.1f kWh", h.Added), fmt.Sprintf("快充电量占比 %.1f%%", 100*h.Fast/h.Added)), metricColumn("估算等效循环", cycle, fmt.Sprintf("记录期内 · 容量参考 %.1f kWh", ref))))
	}
	var values []float64
	low, high := math.Inf(1), 0.
	for _, v := range h.Monthly {
		if v == nil {
			values = append(values, math.NaN())
			continue
		}
		values = append(values, *v)
		low = min(low, *v)
		high = max(high, *v)
	}
	if high > 0 {
		for i := range values {
			values[i] -= low
		}
		card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: fmt.Sprintf("**近 12 月可用容量**　%s\n%s　%.1f–%.1f kWh\n<font color='grey'>截至 %s · 每月最少 3 次有效充电，· 为样本不足</font>", sparkline(values), "低至高", low, high, now.Format("2006-01"))})
	}
}

// Unpriced home sessions only. Keep estimates separate from recorded currency.
type estimateTotal struct {
	sessions int
	amount   float64
}

func estimatedHomeCosts(ctx context.Context, db *sql.DB, cfg config, w reportWindow) (map[int]estimateTotal, error) {
	return homeCosts(ctx, db, cfg, w, nil)
}
func homeCosts(ctx context.Context, db *sql.DB, cfg config, w reportWindow, amounts map[int]float64) (map[int]estimateTotal, error) {
	out := map[int]estimateTotal{}
	if len(cfg.tariff) == 0 || len(cfg.homeChargingIDs) == 0 {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT cp.id,cp.car_id,cp.start_date,cp.end_date,cp.charge_energy_added,cp.charge_energy_used,ch.date,ch.charge_energy_added
 FROM charging_processes cp JOIN charges ch ON ch.charging_process_id=cp.id AND ch.date BETWEEN cp.start_date AND cp.end_date
 WHERE cp.start_date<$2 AND cp.end_date>$1 AND cp.end_date>cp.start_date AND cp.cost IS NULL
 AND ($3::int[] IS NULL OR cp.car_id=ANY($3)) AND cp.geofence_id=ANY($4::int[]) ORDER BY cp.id,ch.date,ch.id`, w.start.UTC(), w.end.UTC(), sqlIDs(cfg.carIDs), sqlIDs(cfg.homeChargingIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var id, car int
	var session chargeSummary
	var samples []chargePoint
	flush := func() {
		if len(samples) == 0 {
			return
		}
		value, ok := tariffAmount(profileCharge(samples, cfg.tariff, w.end.Location()), session.added, session.used)
		if ok {
			if amounts != nil {
				amounts[id] = value
			}
			total := out[car]
			total.sessions++
			total.amount += value * float64(minTime(session.end, w.end).Sub(laterTime(session.start, w.start))) / float64(session.duration)
			out[car] = total
		}
		samples = samples[:0]
	}
	for rows.Next() {
		var next, c int
		var s chargeSummary
		var p chargePoint
		if err = rows.Scan(&next, &c, &s.start, &s.end, &s.added, &s.used, &p.At, &p.KWh); err != nil {
			return nil, err
		}
		if next != id {
			flush()
			id, car, session = next, c, s
			session.duration = s.end.Sub(s.start)
		}
		samples = append(samples, p)
	}
	flush()
	return out, rows.Err()
}
func (t estimateTotal) line() string {
	return fmt.Sprintf("另有 %d 次家充未记账 · 分时估算 %.2f", t.sessions, t.amount)
}
