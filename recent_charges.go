package main

import (
	"context"
	"database/sql"
	"time"
)

func appendRecentCharges(ctx context.Context, card *feishuCard, db *sql.DB, selected map[int]bool, zone *time.Location, cfg config) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, `
SELECT cp.id,c.id, coalesce(c.name,''), cp.geofence_id,cp.address_id,cp.start_date,cp.end_date,
 cp.start_battery_level,cp.end_battery_level,cp.start_rated_range_km,cp.end_rated_range_km,
 cp.charge_energy_added,cp.charge_energy_used,cp.cost
FROM charging_processes cp JOIN cars c ON cp.car_id=c.id
WHERE cp.end_date>cp.start_date AND ($1::int[] IS NULL OR c.id=ANY($1))
ORDER BY cp.end_date DESC,cp.id DESC LIMIT 3`, sqlIDs(selected))
	if err != nil {
		return err
	}
	defer rows.Close()
	var places []historicalDrive
	var sessions []chargeSummary
	for rows.Next() {
		var p historicalDrive
		var s chargeSummary
		if err := rows.Scan(&s.id, &p.carID, &p.carName, &p.startGeofence, &p.startAddress, &s.start, &s.end, &s.from, &s.to, &s.startRangeKM, &s.endRangeKM, &s.added, &s.used, &s.cost); err != nil {
			return err
		}
		p.id = s.id
		s.fence = p.startGeofence
		s.duration = s.end.Sub(s.start)
		places = append(places, p)
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(sessions) == 0 {
		card.Elements = append(card.Elements, cardNote("暂无已结束的充电记录。"))
		return nil
	}
	chargeNames(ctx, db, cfg, places)
	for i, s := range sessions {
		if i > 0 {
			card.Elements = append(card.Elements, cardElement{Tag: "hr"})
		}
		p := places[i]
		if !showChargePlace(cfg.current()) {
			p.origin = "地点已隐藏"
		} else if p.origin == "" {
			p.origin = "地点未记录"
		}
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(p.carID, p.carName) + " · " + p.origin)}, cardNote(cardPeriod(s.start, s.end, zone)))
		cfg.reportZone = zone
		analyzeCharge(ctx, db, &s, cfg)
		appendChargeMetrics(card, s)
	}
	return nil
}
