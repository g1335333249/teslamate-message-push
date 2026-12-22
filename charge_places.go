package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/lib/pq"
	bolt "go.etcd.io/bbolt"
)

// Older schemas may omit position_id. Only use a stationary observation
// from this car near plug-in, never the car's current location for old bills.
const chargeLocationSQL = `
SELECT cp.id, cp.car_id, cp.start_date,
 coalesce(linked.latitude, nearby.latitude), coalesce(linked.longitude, nearby.longitude)
FROM charging_processes cp
LEFT JOIN positions linked ON linked.id=CAST(to_jsonb(cp)->>'position_id' AS bigint)
 AND linked.car_id=cp.car_id AND linked.latitude IS NOT NULL AND linked.longitude IS NOT NULL
 AND (linked.latitude<>0 OR linked.longitude<>0)
LEFT JOIN LATERAL (
 SELECT p.latitude,p.longitude FROM positions p
 WHERE linked.id IS NULL AND p.car_id=cp.car_id AND p.drive_id IS NULL AND coalesce(p.speed,0)=0
 AND p.date BETWEEN cp.start_date - interval '5 minutes' AND cp.start_date + interval '5 minutes'
 AND p.latitude IS NOT NULL AND p.longitude IS NOT NULL AND (p.latitude<>0 OR p.longitude<>0)
 ORDER BY abs(extract(epoch FROM p.date-cp.start_date)),p.id DESC LIMIT 1
) nearby ON true WHERE cp.id=ANY($1::int[])`

func stationKey(p historicalDrive) string {
	if k := placeKey(p.startGeofence, p.startAddress); k != "" {
		return k
	}
	if p.origin == "" {
		return ""
	}
	// Keep the raw location out of station preference keys.
	digest := sha256.Sum256([]byte(p.origin))
	return fmt.Sprintf("s%x", digest[:12])
}

func showChargePlace(c config) bool { return !c.on("privacy") && c.on("chargePlaces") }

// The caller supplies the charging_process ID (not a drive ID) and vehicle.
// Negative IDs isolate station names from drive names in the shared cache.
func chargeNames(ctx context.Context, db *sql.DB, c config, places []historicalDrive) {
	if !showChargePlace(c) || len(places) == 0 || db == nil {
		return
	}
	loadDrivePlaceNames(ctx, db, places)
	if !c.on("maps") || c.mapStyle.amap == nil {
		return
	}
	ids := pq.Int64Array{}
	byID := map[int]int{}
	for i, p := range places {
		if p.origin == "" && p.id > 0 {
			ids = append(ids, int64(p.id))
			byID[p.id] = i
		}
	}
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	rows, err := db.QueryContext(ctx, chargeLocationSQL, ids)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var car, id int
		var start time.Time
		var lat, lon sql.NullFloat64
		if rows.Scan(&id, &car, &start, &lat, &lon) != nil {
			continue
		}
		index, ok := byID[id]
		if !ok || places[index].carID != car || !lat.Valid || !lon.Valid || !(math.Abs(lat.Float64) <= 90 && math.Abs(lon.Float64) <= 180) {
			continue
		}
		p := &places[index]
		p.start = start
		p.route.first = &gpsFix{point: coordinate{lat.Float64, lon.Float64}, at: start}
	}
	if rows.Err() != nil {
		return
	}
	resolveChargeNames(ctx, c, places)
}

func resolveChargeNames(ctx context.Context, c config, places []historicalDrive) {
	if !showChargePlace(c) || !c.on("maps") {
		return
	}
	var cache journalPlaces
	lookup := &cache
	if c.store != nil {
		lookup = &c.store.chargingNames
	}
	candidates := make([]historicalDrive, len(places))
	for i, p := range places {
		candidates[i] = p
		candidates[i].id = -p.id
	}
	lookup.mu.Lock()
	for i := range candidates {
		d := &candidates[i]
		if d.origin == "" {
			d.origin = lookup.names[d.stop(false)]
		}
	}
	lookup.mu.Unlock()
	if c.store != nil && c.on("addressCache") {
		_ = c.store.db.View(func(tx *bolt.Tx) error {
			b := tx.Bucket(extrasBucket)
			for i := range candidates {
				d := &candidates[i]
				if d.origin != "" {
					continue
				}
				var entry cachedStop
				if raw := b.Get([]byte(d.stop(false).storeKey())); raw != nil && json.Unmarshal(raw, &entry) == nil && time.Now().Before(entry.Expires) {
					d.origin = entry.Name
				}
			}
			return nil
		})
	}
	// Bound network work for year-long ledger queries. Cached stops do not
	// consume the budget. Repeat visits fill another batch when needed.
	budget := 16
	pending := map[coordinate]bool{}
	for i := range candidates {
		d := &candidates[i]
		if d.origin != "" || d.route.first == nil {
			continue
		}
		p := d.route.first.point
		if !pending[p] {
			if budget == 0 {
				d.route.first = nil
				continue
			}
			pending[p] = true
			budget--
		}
	}
	lookup.resolve(ctx, c, candidates)
	if !showChargePlace(c.current()) {
		return
	}
	for i, d := range candidates {
		places[i].origin = d.origin
	}
}

// An event is matched by its actual event time, including on a retry. For
// the active phone view use only an unfinished session.
func chargePlaceAt(ctx context.Context, db *sql.DB, c config, car int, at time.Time) string {
	if !showChargePlace(c) || db == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	var d historicalDrive
	d.carID = car
	var eventTime any
	if !at.IsZero() {
		eventTime = at.UTC()
	}
	err := db.QueryRowContext(ctx, `SELECT id,geofence_id,address_id FROM charging_processes
 WHERE car_id=$1 AND (($2::timestamp IS NULL AND end_date IS NULL) OR
 ($2::timestamp IS NOT NULL AND start_date<=$2::timestamp + interval '2 minutes'
 AND coalesce(end_date,now() at time zone 'UTC')>=$2::timestamp - interval '2 minutes'))
 ORDER BY CASE WHEN $2::timestamp BETWEEN start_date AND coalesce(end_date,now() at time zone 'UTC') THEN 0 ELSE 1 END,
 start_date DESC,id DESC LIMIT 1`, car, eventTime).Scan(&d.id, &d.startGeofence, &d.startAddress)
	if err == sql.ErrNoRows && !at.IsZero() && c.on("maps") && c.mapStyle.amap != nil {
		// A start notification may precede the charging_process insert.
		var p coordinate
		err = db.QueryRowContext(ctx, `SELECT latitude,longitude FROM positions
 WHERE car_id=$1 AND drive_id IS NULL AND coalesce(speed,0)=0
 AND date BETWEEN $2::timestamp-interval '5 minutes' AND $2::timestamp
 AND latitude BETWEEN -90 AND 90 AND longitude BETWEEN -180 AND 180
 ORDER BY date DESC,id DESC LIMIT 1`, car, eventTime).Scan(&p.lat, &p.lon)
		if err != nil || gcj02(p) == p || !showChargePlace(c.current()) {
			return ""
		}
		name, e := c.mapStyle.amap.address(ctx, p)
		if e == nil && showChargePlace(c.current()) {
			return name
		}
		return ""
	}
	if err != nil {
		return ""
	}
	places := []historicalDrive{d}
	chargeNames(ctx, db, c, places)
	if !showChargePlace(c.current()) {
		return ""
	}
	return places[0].origin
}

func appendChargePlace(card *feishuCard, place string) {
	if place != "" {
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain("充电地点　" + place)})
	}
}
