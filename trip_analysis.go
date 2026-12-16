package main

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

func capacityFor(cfg config, id int, b batteryUsage) float64 {
	if b.capacity.Valid && b.capacity.Float64 > 0 {
		return b.capacity.Float64
	}
	if cfg.sentryCapacity[id] > 0 {
		return cfg.sentryCapacity[id]
	}
	if b.baseline > 0 {
		return b.baseline
	}
	return cfg.newCapacity[id]
}

func energyFlow(row vehicleUsage, cap float64, from, to *int, added *float64) string {
	drive := "采样不全"
	if row.energyDrives == row.drives {
		drive = fmt.Sprintf("%.2f kWh", row.drivingKWh)
	}
	parts := []string{"行驶 " + drive}
	for i, drain := range []parkingDrainTotal{row.sentryDrain, row.standbyDrain} {
		text := fmt.Sprintf("%d%%", drain.points)
		if cap > 0 {
			text = fmt.Sprintf("约 %.2f kWh", cap*float64(drain.points)/100)
		}
		parts = append(parts, []string{"哨兵期间 ", "其他停车 "}[i]+text)
	}
	if cap > 0 && from != nil && to != nil && added != nil && row.energyDrives == row.drives {
		diff := cap*float64(*from-*to-row.standbyDrain.points-row.sentryDrain.points)/100 + *added - row.drivingKWh
		if diff < 0 {
			parts = append(parts, fmt.Sprintf("估算差异 %+.2f kWh", diff))
		} else {
			parts = append(parts, fmt.Sprintf("未归类约 %.2f kWh", diff))
		}
	}
	return strings.Join(parts, " · ") + "\n停车只计观测掉电，差额受采样和电量取整影响。"
}

func appendFlow(cfg config, row vehicleUsage) string {
	b := row.battery
	if b == nil {
		return ""
	}
	var start, end *int
	var charge *float64
	if b.first.Valid && b.last.Valid {
		start, end = &b.first.V, &b.last.V
	}
	if row.charges == row.energyCharges {
		charge = &row.chargedKWh
	}
	return energyFlow(row, capacityFor(cfg, row.id, *b), start, end, charge)
}

// Only use a completed charge as the start of an unplugged interval.
func cycleReport(ctx context.Context, db *sql.DB, cfg config, v vehicleSnapshot, now time.Time) (feishuCard, int, error) {
	card := newTeslaMateCard("本轮续航报告", "green")
	var prev int
	var start time.Time
	var soc sql.Null[int]
	var km sql.NullFloat64
	err := db.QueryRowContext(ctx, `SELECT id,end_date,end_battery_level,end_rated_range_km FROM charging_processes WHERE car_id=$1 AND end_date<$2 AND end_date>start_date ORDER BY end_date DESC LIMIT 1`, v.id, now.UTC()).Scan(&prev, &start, &soc, &km)
	if err != nil {
		return card, 0, err
	}
	start = start.In(now.Location())
	w := reportWindow{kind: daily, start: start, end: now}
	ids := map[int]bool{v.id: true}
	rows, err := readVehicleUsage(ctx, db, w, ids)
	if err != nil {
		return card, 0, err
	}
	if len(rows) == 0 || rows[0].drives == 0 {
		return card, 0, sql.ErrNoRows
	}
	row := rows[0]
	if cfg.store != nil {
		s, e := cfg.store.parkingDrainTotals(start, now, ids, sentryBucket)
		if e != nil {
			return card, 0, e
		}
		d, e := cfg.store.parkingDrainTotals(start, now, ids, standbyBucket)
		if e != nil {
			return card, 0, e
		}
		row.sentryDrain, row.standbyDrain = s[v.id], d[v.id]
	}
	series, err := readSamples(ctx, db, w, ids, true, false)
	if err != nil {
		return card, 0, err
	}
	var t driveTotals
	for _, s := range series[v.id] {
		t.add(s, start, now)
	}
	bat, _ := readBatteryTrends(ctx, db, w, cfg)
	b := bat[v.id]
	var first *int
	if soc.Valid {
		first = &soc.V
	}
	if v.offline {
		v.battery = nil
		v.ratedRangeKM = nil
	}
	if v.battery == nil && b.last.Valid {
		v.battery = &b.last.V
	}
	if v.ratedRangeKM == nil {
		v.ratedRangeKM = rangeReading(b.lastRange)
	}
	battery, detail := batteryChange(first, v.battery)
	delta, change := ratedRangeChange(rangeReading(km), v.ratedRangeKM)
	card.Elements = append(card.Elements, cardNote(displayCar(v.id, v.name)+" · "+cardPeriod(start, now, cfg.reportZone)),
		metricRow(metricColumn("电量变化", battery, detail), metricColumn("表显续航", delta, change)),
		usageDrivingMetrics(row))
	if t.covered == row.drives && t.drop > 0 {
		card.Elements = append(card.Elements, metricText("行驶续航达成率", cfg.rangeBands.format(100*t.gps/t.drop), fmt.Sprintf("GPS %.2f km / 行驶表显减少 %.2f km", t.gps, t.drop)))
	} else {
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("完整 GPS 和表显数据覆盖 %d/%d 段", t.covered, row.drives)))
	}
	if first != nil && v.battery != nil && *first-*v.battery >= 5 && row.distanceDrives == row.drives {
		card.Elements = append(card.Elements, metricText("本轮满电推算", fmt.Sprintf("%.0f km", row.distanceKM*100/float64(*first-*v.battery)), "包含停车耗电"))
	}
	zero := 0.
	if cfg.on("flows") {
		card.Elements = append(card.Elements, cardNote(energyFlow(row, capacityFor(cfg, v.id, b), first, v.battery, &zero)))
	}
	return card, prev, nil
}

func bandIndex(d driveSample) int {
	if !d.end.After(d.start) {
		return -1
	}
	kmh := d.distance.Float64 / d.end.Sub(d.start).Hours()
	for i, limit := range []float64{30, 60, 80, 100, math.Inf(1)} {
		if kmh < limit {
			return i
		}
	}
	return -1
}

func bandsText(ds []driveSample, temperature bool) string {
	var bins [5]driveTotals
	labels := []string{"<30", "30–60", "60–80", "80–100", "≥100"}
	title := "按行程均速（km/h）"
	if temperature {
		title = "按车外均温（°C）"
		labels = []string{"<0", "0–10", "10–20", "20–30", "≥30"}
	}
	for _, d := range ds {
		i := bandIndex(d)
		if temperature {
			if !d.environment.outside.Valid {
				continue
			}
			i = max(0, min(4, int(math.Floor(d.environment.outside.Float64/10))+1))
		}
		if i >= 0 {
			bins[i].add(d, d.start, d.end)
		}
	}
	lines := []string{title}
	best := -1
	n := 0
	for i, b := range bins {
		if b.pairedKM < 1 {
			continue
		}
		rate := b.pairedEnergy / b.pairedKM
		lines = append(lines, fmt.Sprintf("%s　%.0f Wh/km · %.1f km", labels[i], rate*1000, b.pairedKM))
		if b.pairedKM >= 30 && rate > 0 {
			n++
			if best < 0 || rate < bins[best].pairedEnergy/bins[best].pairedKM {
				best = i
			}
		}
	}
	if !temperature && n >= 2 {
		lines = append(lines, "样本中最低能耗区间 "+labels[best]+" km/h")
	}
	if len(lines) == 1 {
		lines = append(lines, "暂无有效样本")
	}
	return strings.Join(lines, "\n")
}

func forecastText(ds []driveSample, b batteryUsage, level *int, temp *float64) string {
	if level == nil || !b.capacity.Valid || b.capacity.Float64 <= 0 {
		return "容量或电量样本不足"
	}
	var total [2][2]driveTotals
	for _, d := range ds {
		i := bandIndex(d)
		if i < 0 || i == 2 {
			continue
		}
		j := 0
		if i >= 3 {
			j = 1
		}
		total[j][0].add(d, d.start, d.end)
		if temp != nil && d.environment.outside.Valid && math.Abs(d.environment.outside.Float64-*temp) <= 5 {
			total[j][1].add(d, d.start, d.end)
		}
	}
	var lines []string
	for i, label := range []string{"城市均速 <60", "高速均速 ≥80"} {
		v := total[i][0]
		scope := "全部气温"
		if total[i][1].pairedKM >= 30 {
			v = total[i][1]
			scope = "当前气温 ±5°C"
		}
		if v.pairedKM < 30 || v.pairedEnergy <= 0 {
			lines = append(lines, label+" km/h · 样本不足 30 km")
			continue
		}
		lines = append(lines, fmt.Sprintf("%s km/h · 约 %.0f km（%s，样本 %.0f km）", label, b.capacity.Float64*float64(*level)/100*v.pairedKM/v.pairedEnergy, scope, v.pairedKM))
	}
	return strings.Join(lines, "\n")
}

func sortedIDs[T any](m map[int]T) []int {
	ids := make([]int, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func combinedJourneys(ds []driveSample, gap time.Duration, zone *time.Location) []string {
	var lines []string
	for i := 0; i < len(ds); {
		j := i + 1
		var km, energy float64
		ok := true
		for j < len(ds) && ds[j].start.Sub(ds[j-1].end) <= gap && !ds[j].start.Before(ds[j-1].end) {
			j++
		}
		for _, d := range ds[i:j] {
			km += d.distance.Float64
			energy += d.energy.Float64
			ok = ok && d.energy.Valid
		}
		if j > i+1 {
			line := fmt.Sprintf("%s → %s · %d 段 · %.1f km · 含停留 %s", ds[i].start.In(zone).Format("01-02 15:04"), ds[j-1].end.In(zone).Format("01-02 15:04"), j-i, km, durationLabel(ds[j-1].end.Sub(ds[i].start)))
			if ok {
				line += fmt.Sprintf(" · %.2f kWh", energy)
			}
			lines = append(lines, line)
		}
		i = j
	}
	if len(lines) == 0 {
		return []string{"暂无符合停留时间条件的连续行程。"}
	}
	return lines[max(0, len(lines)-10):]
}

func commuteCosts(ds []driveSample, c config) string {
	type stats struct {
		count   int
		elapsed time.Duration
		km, kwh float64
		priced  int
	}
	routes := map[string]stats{}
	for _, d := range ds {
		key := routeIdentity(d.historicalDrive)
		if key == "" {
			continue
		}
		a := routes[key]
		a.count++
		a.km += d.distance.Float64
		a.elapsed += d.end.Sub(d.start)
		if d.energy.Valid {
			a.kwh += d.energy.Float64
			a.priced++
		}
		routes[key] = a
	}
	var best stats
	for _, a := range routes {
		if a.count > best.count || a.count == best.count && a.km > best.km {
			best = a
		}
	}
	if best.count < 2 {
		return "本月没有足够的同向通勤样本"
	}
	text := fmt.Sprintf("本月最常走同向路线 %d 次 · %.1f km · %s", best.count, best.km, durationLabel(best.elapsed))
	if best.priced == best.count && c.prices.electric > 0 {
		text += fmt.Sprintf(" · 电费约 %.2f 元", best.kwh*c.prices.electric)
	}
	return text
}

func comparePeriods(ctx context.Context, db *sql.DB, c config, now time.Time) (map[int]string, error) {
	out := map[int]string{}
	month := midnight(now).AddDate(0, 0, 1-now.Day())
	q := month.AddDate(0, -((int(month.Month()) - 1) % 3), 0)
	for _, pair := range []struct {
		title            string
		a, b, prior, end time.Time
	}{{"上月同比", month.AddDate(0, -1, 0), month, month.AddDate(-1, -1, 0), month.AddDate(-1, 0, 0)}, {"上季度环比", q.AddDate(0, -3, 0), q, q.AddDate(0, -6, 0), q.AddDate(0, -3, 0)}} {
		rows, e := readVehicleUsage(ctx, db, reportWindow{start: pair.a, end: pair.b}, c.carIDs)
		if e != nil {
			return nil, e
		}
		prev, e := readVehicleUsage(ctx, db, reportWindow{start: pair.prior, end: pair.end}, c.carIDs)
		if e != nil {
			return nil, e
		}
		for _, r := range rows {
			for _, p := range prev {
				if p.id == r.id {
					text := fmt.Sprintf("%s · %.1f km（%+.1f km）", pair.title, r.distanceKM, r.distanceKM-p.distanceKM)
					if r.energyDistanceKM > 0 && p.energyDistanceKM > 0 {
						text += fmt.Sprintf(" · 能耗 %+.0f Wh/km", 1000*(r.energyWithDistanceKWh/r.energyDistanceKM-p.energyWithDistanceKWh/p.energyDistanceKM))
					}
					out[r.id] += text + "\n"
				}
			}
		}
	}
	return out, nil
}

func detailAnalysis(ctx context.Context, db *sql.DB, c config, cmd string, now time.Time, card *feishuCard) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	w := commandWindow("本月总结", now)
	if cmd == "查对比" {
		if !c.on("yearCompare") {
			return nil
		}
		m, e := comparePeriods(ctx, db, c, now)
		if e != nil {
			return e
		}
		for _, id := range sortedIDs(m) {
			card.Elements = append(card.Elements, cardNote(displayCar(id, "")+"\n"+m[id]))
		}
		return nil
	}
	if cmd == "查账本" {
		if !c.on("ledger") || c.store == nil {
			return nil
		}
		rows, e := readVehicleUsage(ctx, db, w, c.carIDs)
		if e != nil {
			return e
		}
		for _, r := range rows {
			f, e := getFinance(ctx, db, c, r.id, w)
			if e != nil {
				return e
			}
			card.Elements = append(card.Elements, cardNote(displayCar(r.id, r.name)+" · 本月已记费用"), metricRow(metricColumn("充电费", fmt.Sprintf("%.2f 元", f.Electric), fmt.Sprintf("%d 次缺费用", f.Missing)), metricColumn("费用合计", fmt.Sprintf("%.2f 元", f.Total), "含本地补录")))
			if len(f.Summary) > 0 {
				card.Elements = append(card.Elements, cardNote(strings.Join(f.Summary, "\n")))
			}
		}
		return nil
	}
	data, e := readSamples(ctx, db, w, c.carIDs, false, false)
	if e != nil {
		return e
	}
	for _, id := range sortedIDs(data) {
		ds := data[id]
		var lines []string
		if cmd == "查旅程" && c.on("journeys") {
			lines = combinedJourneys(ds, c.minutes("mergeMinutes"), now.Location())
		}
		if cmd == "查用车分析" {
			if c.on("temperature") {
				lines = append(lines, bandsText(ds, true))
			}
			if c.on("speedBands") {
				lines = append(lines, bandsText(ds, false))
			}
			if c.on("commuting") {
				lines = append(lines, commuteCosts(ds, c))
			}
		}
		if len(lines) > 0 {
			card.Elements = append(card.Elements, cardNote(displayCar(id, "")+" · 本月"), cardElement{Tag: "div", Text: plain(strings.Join(lines, "\n\n"))})
		}
	}
	return nil
}
