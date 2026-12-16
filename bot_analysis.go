package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

func serviceCard(name string, cfg config, db bool) feishuCard {
	card := newTeslaMateCard(name, "turquoise")
	if name == "查配置" {
		var events []string
		for key, label := range eventTitles {
			if !cfg.eventEnabled(key) || key == chargeLevel && len(cfg.chargeLevels) == 0 || key == unplugReminder && cfg.unplugDelay == 0 || key == parkingSummary && cfg.parkingMinimum == 0 || key == geofenceChange && len(cfg.geofences) == 0 {
				continue
			}
			events = append(events, label)
		}
		sort.Strings(events)
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(strings.Join(events, " · "))}, cardNote(fmt.Sprintf("低电量 %d%% · 哨兵掉电 %d%% · 停车总结 %d 分钟", cfg.lowBatteryPct, cfg.sentryThreshold, int(cfg.parkingMinimum.Minutes()))), cardNote(fmt.Sprintf("报告时区 %v · 续航分级 %v", cfg.reportZone, cfg.rangeBands)))
		return card
	}
	for _, key := range []string{healthMQTT, healthDB} {
		status := "未知"
		if cfg.health != nil {
			status = "正常"
			if !cfg.health.healthy(key) {
				status = "异常"
				card.Header.Template = "orange"
			}
		}
		if key == healthDB && !db {
			status = "未配置"
		}
		card.Elements = append(card.Elements, cardNote(key+" · "+status))
	}
	base := "未启用"
	if p := cfg.mapStyle.pages; p != nil {
		base = "备用底图"
		if p.amap != nil {
			base = "高德优先"
		}
	}
	card.Elements = append(card.Elements, cardNote("交互地图配置 · "+base))
	if cfg.outbox != nil {
		entries, err := cfg.outbox.records(cfg.carIDs)
		if err != nil {
			card.Elements = append(card.Elements, cardNote("无法读取投递日志"))
			return card
		}
		counts := map[string]int{}
		for _, e := range entries {
			counts[e.Status]++
		}
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("最近 %d 条车辆通知 · 重试中 %d · 已过期 %d", len(entries), counts["重试中"], counts["已过期"])))
	}
	return card
}

func appendDayDrives(ctx context.Context, card *feishuCard, db *sql.DB, cfg config, w reportWindow, cmd botCommand) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data, err := readSamples(ctx, db, w, cfg.carIDs, false, false)
	if err != nil {
		return err
	}
	var list []historicalDrive
	for _, rows := range data {
		for _, d := range rows {
			if !d.start.Before(w.start) {
				list = append(list, d.historicalDrive)
			}
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].start.Equal(list[j].start) {
			return list[i].id < list[j].id
		}
		return list[i].start.Before(list[j].start)
	})
	card.Elements = append(card.Elements, cardNote(fmt.Sprintf("%s · 当天出发的已结束行程 %d 段", w.start.Format("2006-01-02"), len(list))))
	if len(list) == 0 {
		return nil
	}
	const size = 8
	page, total := max(1, cmd.page), (len(list)+size-1)/size
	if page > total {
		card.Elements = append(card.Elements, cardNote(fmt.Sprintf("当日只有 %d 页。", total)))
		return nil
	}
	if total > 1 {
		note := fmt.Sprintf("第 %d / %d 页", page, total)
		if page < total {
			note += fmt.Sprintf(" · 下一页请发送 查行程 %s 第%d页", cmd.date, page+1)
			if cmd.carID != 0 {
				note += fmt.Sprintf(" #%d", cmd.carID)
			}
		}
		card.Elements = append(card.Elements, cardNote(note))
	}
	batch := list[(page-1)*size : min(page*size, len(list))]
	if !cfg.on("privacy") {
		loadDrivePlaceNames(ctx, db, batch)
	}
	if cfg.mapStyle.pages != nil {
		if err = loadDriveTraces(ctx, db, batch); err != nil {
			card.Elements = append(card.Elements, cardNote("轨迹暂不可用，仅展示行程记录。"))
		}
	}
	var lines []string
	for _, d := range batch {
		label := fmt.Sprintf("#%d　%s → %s", d.carID, d.start.In(w.start.Location()).Format("15:04"), d.end.In(w.start.Location()).Format("15:04"))
		if d.distance.Valid {
			label += fmt.Sprintf(" · %.2f km", d.distance.Float64)
		}
		if d.energy.Valid {
			label += fmt.Sprintf(" · %.2f kWh", d.energy.Float64)
		}
		if d.origin != "" || d.destination != "" {
			label += "\n" + d.origin + " → " + d.destination
		}
		lines = append(lines, label)
		legs, _, levels := d.route.energyLegs(cfg.mapStyle.lowWhKM, cfg.mapStyle.highWhKM)
		if button, ok := cfg.mapStyle.pages.button(&d.route, legs, levels, [2]string{d.origin, d.destination}, cfg.mapStyle); ok {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(strings.Join(lines, "\n"))}, cardElement{Tag: "action", Actions: []cardElement{button}})
			lines = nil
		}
	}
	if len(lines) > 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(strings.Join(lines, "\n"))})
	}
	return nil
}

func appendAnalysis(ctx context.Context, card *feishuCard, name string, db *sql.DB, cfg config, now time.Time, snapshots func() ([]vehicleSnapshot, bool)) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	w := reportWindow{start: now.AddDate(0, 0, -90), end: now}
	if name == "查续航" {
		w.start = now.AddDate(0, 0, -30)
	}
	rows, err := readVehicleUsage(ctx, db, w, cfg.carIDs)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		card.Elements = append(card.Elements, cardNote("未找到所选车辆。"))
		return nil
	}
	if name == "查续航" {
		batteries, err := readBatteryUsage(ctx, db, w, cfg.carIDs)
		if err != nil {
			return err
		}
		var samples map[int][]driveSample
		if cfg.on("forecast") {
			samples, _ = readSamples(ctx, db, w, cfg.carIDs, false, false)
		}
		cars, connected := snapshots()
		for _, row := range rows {
			b := batteries[row.id]
			var level *int
			var temp *float64
			if b.usable.Valid {
				level = &b.usable.V
			} else if b.last.Valid {
				level = &b.last.V
			}
			source := "历史末次电量"
			for _, v := range cars {
				if v.id == row.id && v.battery != nil && connected && !v.offline {
					level = v.battery
					temp = v.telemetry.outside
					source = "最近上报电量"
				}
			}
			value := "样本不足"
			detail := "需要容量、电量与最近 30 天有效能耗"
			if level != nil && b.capacity.Valid && row.energyDistanceKM > 0 && row.energyWithDistanceKWh > 0 {
				per := row.energyWithDistanceKWh / row.energyDistanceKM
				value = fmt.Sprintf("约 %.0f km", b.capacity.Float64*float64(*level)/100/per)
				detail = fmt.Sprintf("%s %d%% · 近 30 天 %.0f Wh/km", source, *level, 1000*per)
			}
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(row.id, row.name))}, metricText("按历史能耗预测", value, detail))
			if cfg.on("forecast") {
				card.Elements = append(card.Elements, cardNote(forecastText(samples[row.id], b, level, temp)))
			}
		}
		card.Elements = append(card.Elements, cardNote("按行驶净耗电折算至 0%，未扣除停车用电和安全余量。"))
		return nil
	}
	data, err := readSamples(ctx, db, w, cfg.carIDs, name == "查排行榜", !cfg.on("privacy"))
	if err != nil {
		return err
	}
	card.Elements = append(card.Elements, cardNote("最近 90 天 · 已结束行程"))
	for _, row := range rows {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(row.id, row.name))})
		list := data[row.id]
		if name == "查通勤" {
			appendCommutes(card, list, now.Location())
			continue
		}
		var longest, efficient, best *driveSample
		for i := range list {
			d := &list[i]
			if validTripMetric(d.distance) && (longest == nil || d.distance.Float64 > longest.distance.Float64) {
				longest = d
			}
			if d.distance.Float64 >= 1 && d.energy.Valid && d.energy.Float64 > 0 && (efficient == nil || d.energy.Float64/d.distance.Float64 < efficient.energy.Float64/efficient.distance.Float64) {
				efficient = d
			}
			if d.gps >= 1 && d.drop > 0 && (best == nil || d.gps/d.drop > best.gps/best.drop) {
				best = d
			}
		}
		var lines []string
		for i, d := range []*driveSample{longest, efficient, best} {
			if d == nil {
				continue
			}
			label := d.start.In(now.Location()).Format("01-02 15:04")
			switch i {
			case 0:
				label += fmt.Sprintf(" · 最远 %.2f km", d.distance.Float64)
			case 1:
				label += fmt.Sprintf(" · 最低能耗 %.0f Wh/km", 1000*d.energy.Float64/d.distance.Float64)
			case 2:
				label += fmt.Sprintf(" · 最高达成率 %.2f%%", 100*d.gps/d.drop)
			}
			lines = append(lines, label)
		}
		if len(lines) == 0 {
			lines = append(lines, "暂无有效行程")
		}
		card.Elements = append(card.Elements, cardNote(strings.Join(lines, "\n")))
		if cfg.on("privacy") {
			continue
		}
		if err = appendChargeLocations(ctx, db, card, row.id, w); err != nil {
			return err
		}
	}
	return nil
}
func appendCommutes(card *feishuCard, list []driveSample, zone *time.Location) {
	groups := map[string][]driveSample{}
	for _, d := range list {
		if k := routeIdentity(d.historicalDrive); k != "" {
			groups[k] = append(groups[k], d)
		}
	}
	var keys []string
	for key, rows := range groups {
		if len(rows) >= 2 {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	sort.SliceStable(keys, func(i, j int) bool { return len(groups[keys[i]]) > len(groups[keys[j]]) })
	if len(keys) == 0 {
		card.Elements = append(card.Elements, cardNote("暂无重复的同向路线，需要至少两次相同起终点记录。"))
	}
	for _, key := range keys[:min(3, len(keys))] {
		group := groups[key]
		d := group[0]
		title := d.origin + " → " + d.destination
		if d.origin == "" || d.destination == "" {
			title = "路线 " + key
		}
		type period struct {
			count   int
			elapsed time.Duration
			totals  driveTotals
		}
		var bins [12]period
		for _, v := range group {
			b := &bins[v.start.In(zone).Hour()/2]
			b.count++
			b.elapsed += v.end.Sub(v.start)
			b.totals.add(v, v.start, v.end)
		}
		lines := []string{fmt.Sprintf("%s · %d 次", title, len(group))}
		best, eligible := -1, 0
		for i, b := range bins {
			if b.count >= 2 {
				eligible++
				if best < 0 || b.elapsed/time.Duration(b.count) < bins[best].elapsed/time.Duration(bins[best].count) {
					best = i
				}
			}
		}
		for i, b := range bins {
			if b.count == 0 {
				continue
			}
			line := fmt.Sprintf("%02d–%02d 时 · %d 次 · 平均 %s", 2*i, 2*i+2, b.count, durationLabel(b.elapsed/time.Duration(b.count)))
			if b.totals.pairedKM > 0 {
				line += fmt.Sprintf(" · %.0f Wh/km", 1000*b.totals.pairedEnergy/b.totals.pairedKM)
			}
			if eligible >= 2 && i == best {
				line += " · 平均用时最短"
			}
			lines = append(lines, line)
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(strings.Join(lines, "\n"))})
	}
}
func appendChargeLocations(ctx context.Context, db *sql.DB, card *feishuCard, id int, w reportWindow) error {
	rows, err := db.QueryContext(ctx, `SELECT geofence_id,CASE WHEN geofence_id IS NULL THEN address_id END,count(*),sum(charge_energy_added)
 FROM charging_processes WHERE car_id=$1 AND end_date>start_date AND end_date>=$2 AND end_date<$3 AND (geofence_id IS NOT NULL OR address_id IS NOT NULL)
 GROUP BY 1,2 ORDER BY 3 DESC,4 DESC LIMIT 5`, id, w.start.UTC(), w.end.UTC())
	if err != nil {
		return err
	}
	defer rows.Close()
	var places []historicalDrive
	var stats []string
	for rows.Next() {
		var p historicalDrive
		var n int
		var k sql.NullFloat64
		if err = rows.Scan(&p.startGeofence, &p.startAddress, &n, &k); err != nil {
			return err
		}
		places = append(places, p)
		line := strconv.Itoa(n) + " 次"
		if k.Valid {
			line += fmt.Sprintf(" · %.1f kWh", k.Float64)
		}
		stats = append(stats, line)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	loadDrivePlaceNames(ctx, db, places)
	lines := []string{"常用充电地点"}
	for i, p := range places {
		label := p.origin
		if label == "" {
			label = placeKey(p.startGeofence, p.startAddress)
		}
		lines = append(lines, label+" · "+stats[i])
	}
	if len(lines) > 1 {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(strings.Join(lines, "\n"))})
	}
	return nil
}
