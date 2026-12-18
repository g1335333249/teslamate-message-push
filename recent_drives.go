package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"
)

type historicalDrive struct {
	dropKM                     float64
	id, carID                  int
	carName                    string
	start, end                 time.Time
	distance, energy           sql.NullFloat64
	startAddress, endAddress   sql.NullInt64
	startGeofence, endGeofence sql.NullInt64
	origin, destination        string
	startReading, endReading   tripReadings
	route                      tripMap
	bands                      rangeThresholds
	environment                driveEnvironment
}

func readRecentDrives(ctx context.Context, db *sql.DB, selected map[int]bool) ([]historicalDrive, error) {
	rows, err := db.QueryContext(ctx, `
SELECT d.id, c.id, coalesce(c.name, ''), d.start_date, d.end_date, d.distance,
       `+completedDriveEnergySQL+`,
       d.start_address_id, d.end_address_id, d.start_geofence_id, d.end_geofence_id,
       a.battery_level, z.battery_level, d.start_rated_range_km, d.end_rated_range_km,d.inside_temp_avg,d.outside_temp_avg,d.ascent,d.descent
FROM drives d JOIN cars c ON c.id = d.car_id
LEFT JOIN positions a ON a.id = d.start_position_id
LEFT JOIN positions z ON z.id = d.end_position_id
CROSS JOIN (SELECT coalesce((SELECT preferred_range::text FROM settings LIMIT 1), 'rated') AS range_kind) b
WHERE d.end_date IS NOT NULL AND ($1::int[] IS NULL OR c.id = ANY($1))
ORDER BY d.end_date DESC, d.id DESC
LIMIT 3`, sqlIDs(selected))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var drives []historicalDrive
	for rows.Next() {
		var d historicalDrive
		var from, to sql.Null[int]
		var startRange, endRange sql.NullFloat64
		if err := rows.Scan(&d.id, &d.carID, &d.carName, &d.start, &d.end, &d.distance, &d.energy,
			&d.startAddress, &d.endAddress, &d.startGeofence, &d.endGeofence,
			&from, &to, &startRange, &endRange, &d.environment.inside, &d.environment.outside, &d.environment.ascent, &d.environment.descent); err != nil {
			return nil, err
		}
		if from.Valid && to.Valid && from.V >= 0 && from.V <= 100 && to.V >= 0 && to.V <= 100 {
			d.startReading.battery, d.endReading.battery = &from.V, &to.V
		}
		d.startReading.ratedRangeKM, d.endReading.ratedRangeKM = rangeReading(startRange), rangeReading(endRange)
		drives = append(drives, d)
	}
	return drives, rows.Err()
}

func loadDriveTraces(ctx context.Context, db *sql.DB, drives []historicalDrive) error {
	ids := make(pq.Int64Array, 0, len(drives))
	traces := make(map[int]*trip, len(drives))
	for _, drive := range drives {
		ids = append(ids, int64(drive.id))
		traces[drive.id] = &trip{carID: drive.carID, started: drive.start, ended: drive.end}
	}
	// Some TeslaMate records reference end points with no drive_id of their own.
	rows, err := db.QueryContext(ctx, `
SELECT d.id, p.date, p.latitude, p.longitude, p.power::text,p.speed,p.elevation,p.battery_level,p.rated_battery_range_km
FROM drives d
CROSS JOIN LATERAL (
  SELECT id, date, latitude, longitude, power,speed,elevation,battery_level,rated_battery_range_km
  FROM positions WHERE drive_id = d.id
  UNION ALL
  SELECT id, date, latitude, longitude, power,speed,elevation,battery_level,rated_battery_range_km
  FROM positions WHERE id IN (d.start_position_id, d.end_position_id) AND drive_id IS DISTINCT FROM d.id
) p
WHERE d.id = ANY($1::int[])
ORDER BY d.id, p.date, p.id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var at sql.NullTime
		var lat, lon sql.NullFloat64
		var power sql.NullString
		var v tripPoint
		if err := rows.Scan(&id, &at, &lat, &lon, &power, &v.Speed, &v.Alt, &v.Battery, &v.Range); err != nil {
			return err
		}
		trace := traces[id]
		if !at.Valid || !lat.Valid || !lon.Valid || !(math.Abs(lat.Float64) <= 90 && math.Abs(lon.Float64) <= 180) {
			trace.breakTrace()
			continue
		}
		trace.reading = v
		trace.location(coordinate{lat.Float64, lon.Float64}, at.Time)
		trace.power(power.String, 1, at.Time)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range drives {
		trace := traces[drives[i].id]
		drives[i].route = trace.mapSnapshot()
	}
	return nil
}

func loadDrivePlaceNames(ctx context.Context, db *sql.DB, drives []historicalDrive) {
	var fenceIDs, addressIDs pq.Int64Array
	for _, d := range drives {
		for _, id := range []sql.NullInt64{d.startGeofence, d.endGeofence} {
			if id.Valid {
				fenceIDs = append(fenceIDs, id.Int64)
			}
		}
		for _, id := range []sql.NullInt64{d.startAddress, d.endAddress} {
			if id.Valid {
				addressIDs = append(addressIDs, id.Int64)
			}
		}
	}
	fences := readDrivePlaceNames(ctx, db, fenceIDs, `SELECT id, coalesce(name, '') FROM geofences WHERE id = ANY($1::int[])`)
	addresses := readDrivePlaceNames(ctx, db, addressIDs, `
SELECT id, coalesce(
    CASE WHEN poi IS NOT NULL OR street IS NOT NULL THEN concat_ws(', ', poi, street, area, city) END,
    nullif(trim(place->>'display_name'), ''),
    CASE WHEN area IS NOT NULL THEN concat_ws(', ', area, city) END, '')
FROM (
    SELECT id, nullif(trim(name), '') AS poi,
           nullif(trim(concat_ws(' ', road, house_number)), '') AS street,
           coalesce(nullif(trim(to_jsonb(a)->>'neighbourhood'), ''), nullif(trim(to_jsonb(a)->>'suburb'), '')) AS area,
           nullif(trim(city), '') AS city, to_jsonb(a) AS place
    FROM addresses a WHERE id = ANY($1::int[])
) AS stops`)
	for i := range drives {
		d := &drives[i]
		d.origin = fences[d.startGeofence.Int64]
		if d.origin == "" {
			d.origin = addresses[d.startAddress.Int64]
		}
		d.destination = fences[d.endGeofence.Int64]
		if d.destination == "" {
			d.destination = addresses[d.endAddress.Int64]
		}
	}
}

func readDrivePlaceNames(ctx context.Context, db *sql.DB, ids pq.Int64Array, query string) map[int64]string {
	if len(ids) == 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, query, ids)
	if err != nil {
		var pg *pq.Error
		if !errors.As(err, &pg) || (pg.Code != "42501" && pg.Code != "42P01") {
			log.Printf("read history location names: %v", err)
		}
		return nil
	}
	defer rows.Close()
	names := make(map[int64]string, len(ids))
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			log.Printf("read history location name: %v", err)
			return names
		}
		names[id] = strings.Join(strings.Fields(name), " ")
	}
	if err := rows.Err(); err != nil {
		log.Printf("read history location names: %v", err)
	}
	return names
}

func appendRecentDrives(ctx context.Context, card *feishuCard, db *sql.DB, selected map[int]bool, zone *time.Location, cfg config, app *feishuImages) error {
	style := cfg.mapStyle
	queryCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	drives, err := readRecentDrives(queryCtx, db, selected)
	if err != nil {
		return err
	}
	if len(drives) == 0 {
		card.Elements = append(card.Elements, cardNote("暂无已结束的行程。"))
		return nil
	}
	if err := loadDriveTraces(queryCtx, db, drives); err != nil {
		log.Printf("read history route points: %v", err)
	}
	if !style.private {
		loadDrivePlaceNames(queryCtx, db, drives)
	}
	cancel()

	zoneName := zone.String()
	if zoneName == "Asia/Shanghai" {
		zoneName = "北京时间"
	}
	card.Elements = append(card.Elements, cardNote(fmt.Sprintf("最近 %d 条已结束的行程 · %s", len(drives), zoneName)))
	routes := make([][]cardElement, len(drives))
	var workers sync.WaitGroup
	limit := make(chan struct{}, 2)
	for i, drive := range drives {
		workers.Add(1)
		go func() {
			defer workers.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			mapCtx, stopMap := context.WithTimeout(ctx, 9*time.Second)
			defer stopMap()
			var uploader *feishuImages
			if app != nil {
				copy := *app
				uploader = &copy
			}
			routes[i] = historicalRouteElements(mapCtx, drive, style, uploader)
		}()
	}
	workers.Wait()
	for i, drive := range drives {
		if i > 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "hr"})
		}
		drive.bands = cfg.rangeBands
		route := routes[i]
		metrics := historicalDriveMetrics(drive, zone)
		if len(route) > 0 && route[0].Tag == "div" {
			metrics[0].Text.Content += "\n" + route[0].Text.Content
			route = route[1:]
		}
		card.Elements = append(card.Elements, metrics...)
		card.Elements = append(card.Elements, drive.route.insightElements()...)
		if line := drive.environment.line(); line != "" {
			card.Elements = append(card.Elements, cardNote(line))
		}
		card.Elements = append(card.Elements, route...)
	}
	card.Elements = append(card.Elements, cardNote("净耗电按 TeslaMate 的续航差和车辆效率估算。平均速度按行驶里程与行程耗时计算。"))
	return nil
}

func historicalDriveMetrics(d historicalDrive, zone *time.Location) []cardElement {
	start, end := d.start.In(zone), d.end.In(zone)
	duration := end.Sub(start)
	elapsed, distance, speed, energy := "暂无数据", "暂无数据", "暂无数据", "暂无数据"
	efficiency := "平均能耗暂无数据"
	if duration > 0 {
		seconds := int(duration / time.Second)
		switch {
		case duration < time.Second:
			elapsed = "不足 1 秒"
		case seconds < 60:
			elapsed = fmt.Sprintf("%d 秒", seconds)
		default:
			elapsed = formatDurationMinutes(seconds / 60)
			if seconds%60 != 0 {
				elapsed += fmt.Sprintf(" %d 秒", seconds%60)
			}
		}
	}
	hasDistance := d.distance.Valid && d.distance.Float64 >= 0 && !math.IsInf(d.distance.Float64, 0)
	if hasDistance {
		distance = fmt.Sprintf("%.2f km", d.distance.Float64)
		if duration > 0 {
			speed = fmt.Sprintf("%.1f km/h", d.distance.Float64/duration.Hours())
		}
	}
	if d.energy.Valid && !math.IsNaN(d.energy.Float64) && !math.IsInf(d.energy.Float64, 0) {
		energy = fmt.Sprintf("约 %.2f kWh", d.energy.Float64)
		if hasDistance && d.distance.Float64 > 0 {
			efficiency = fmt.Sprintf("平均能耗 **%.0f Wh/km**", d.energy.Float64*1000/d.distance.Float64)
		}
	}
	battery, batteryDetail := batteryChange(d.startReading.battery, d.endReading.battery)
	ratedRange, rangeDetail := ratedRangeChange(d.startReading.ratedRangeKM, d.endReading.ratedRangeKM)
	var gpsDistance float64
	for _, leg := range d.route.legs {
		gpsDistance += leg.km
	}
	period := metricRow(metricColumn("开始时间", start.Format("15:04:05"), start.Format("2006-01-02")), metricColumn("结束时间", end.Format("15:04:05"), end.Format("2006-01-02")))
	if midnight(start).Equal(midnight(end)) {
		period = cardNote(cardPeriod(start, end, zone))
	}
	return []cardElement{
		{Tag: "div", Text: plain(displayCar(d.carID, d.carName))},
		period,
		metricRow(metricColumn("行程耗时", elapsed, ""), metricColumn("行驶里程", distance, "")),
		metricRow(metricColumn("平均速度", speed, ""), metricColumn("行驶净耗电", energy, efficiency)),
		metricRow(metricColumn("本次耗电", battery, batteryDetail), metricColumn("表显续航", ratedRange, rangeDetail)),
		rangeAchievementMetric(d.startReading.ratedRangeKM, d.endReading.ratedRangeKM, gpsDistance, d.route.hasCompleteGPS(), d.bands),
	}
}

func historicalRouteElements(ctx context.Context, d historicalDrive, style mapStyle, app *feishuImages) (elements []cardElement) {
	first, last := d.route.first, d.route.last
	if first == last {
		last = nil
	}
	var placeNames <-chan [2]string
	if !style.private && (d.origin != "" || d.destination != "" || first != nil) {
		placeNames = startTripPlaceLookup(ctx, style.amap, first, last, d.origin, d.destination)
	}
	legs, _, levels := d.route.energyLegs(style.lowWhKM, style.highWhKM)

	switch {
	case first == nil:
		elements = append(elements, cardNote("暂无可用的历史 GPS 轨迹。"))
	case style.private:
		elements = append(elements, cardNote("隐私保护中，已隐藏静态图片。"))
	case app == nil:
		elements = append(elements, cardNote("已记录起终点位置。飞书地图图片需要应用的图片上传权限。"))
	default:
		imageKey, attribution, err := app.historyImage(ctx, d, legs, levels, style)
		if err != nil {
			log.Printf("history map unavailable for drive %d: %v", d.id, err)
			elements = append(elements, cardNote("路线图片暂时无法上传。"))
		} else {
			elements = append(elements, cardElement{Tag: "img", Image: imageKey, Alt: plain("行程起终点与 GPS 路线"), Mode: "fit_horizontal", Preview: true})
			switch {
			case len(legs) == 0:
				attribution += " · 轨迹点不足，仅标出已记录位置"
			case d.route.gaps > 0:
				attribution += " · 定位间断处留空"
			}
			elements = append(elements, cardNote(attribution))
			for _, leg := range legs {
				if leg.band != energyMissing {
					elements = append(elements, cardNote(routeEnergyLegend))
					break
				}
			}
		}
	}
	var names [2]string
	if placeNames != nil {
		names = <-placeNames
		places := "A 起点 · " + names[0] + "\nB 终点 · " + names[1]
		elements = append([]cardElement{{Tag: "div", Text: plain(places)}}, elements...)
	}
	if buttons := routeMapButtons(&d.route, legs, levels, names, style); len(buttons) > 0 {
		elements = append(elements, cardElement{Tag: "action", Actions: buttons})
	}
	return elements
}
