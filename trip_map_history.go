package main

import (
	"context"
	"database/sql"
	"log"
	"time"
)

// tripMapSource is persisted with a link and stripped from the browser response.
type tripMapSource struct {
	CarID   int       `json:"carId"`
	Started time.Time `json:"started"`
}

func (p *tripMapPages) restoreStoredTrip(ctx context.Context, snapshot browserTrip) (browserTrip, bool) {
	if p.historyDB == nil || snapshot.State == "driving" ||
		(snapshot.Ended != "" && (len(snapshot.Segments) != 0 || snapshot.Source == nil)) {
		return browserTrip{}, false
	}
	start, carID, tolerance := time.Time{}, 0, 5*time.Second
	if snapshot.Source != nil {
		start, carID = snapshot.Source.Started, snapshot.Source.CarID
		if carID <= 0 || (len(p.carIDs) != 0 && !p.carIDs[carID]) {
			return browserTrip{}, false
		}
	} else {
		// Older links have a start location and a timestamp rounded to the minute.
		// Only recover them for a single-car database.
		if snapshot.From == nil {
			return browserTrip{}, false
		}
		var err error
		start, err = time.ParseInLocation("2006-01-02 15:04", snapshot.Started, p.zone)
		if err != nil {
			return browserTrip{}, false
		}
		tolerance += time.Minute
	}
	if start.IsZero() {
		return browserTrip{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	drive, err := findMapDrive(ctx, p.historyDB, carID, start.Add(-45*time.Second), start.Add(tolerance))
	if err != nil {
		log.Printf("look up stored map route: %v", err)
		return browserTrip{}, false
	}
	if drive == nil || (len(p.carIDs) != 0 && !p.carIDs[drive.carID]) {
		return browserTrip{}, false
	}
	if drive.end.IsZero() {
		if snapshot.Ended != "" {
			return browserTrip{}, false
		}
	} else {
		lastObserved := start
		if snapshot.FixAt != nil && snapshot.FixAt.After(lastObserved) {
			lastObserved = *snapshot.FixAt
		}
		if drive.end.Add(driveGrace).Before(lastObserved) {
			return browserTrip{}, false
		}
	}
	drives := []historicalDrive{*drive}
	if err := loadDriveTraces(ctx, p.historyDB, drives); err != nil {
		log.Printf("restore completed map route: %v", err)
		return browserTrip{}, false
	}
	route := drives[0].route
	route.carID = drive.carID
	if route.first == nil || route.last == nil {
		return browserTrip{}, false
	}
	if snapshot.From != nil {
		first := coordinate{snapshot.From.Point[0], snapshot.From.Point[1]}
		if distanceKM(first, route.first.point) > 0.2 {
			return browserTrip{}, false
		}
	}
	ended := !route.ended.IsZero()
	if ended {
		loadDrivePlaceNames(ctx, p.historyDB, drives)
	}
	origin := drives[0].origin
	if origin == "" && snapshot.From != nil {
		origin = snapshot.From.Name
	}
	result := liveBrowserTrip(route, route.last, [2]string{origin, drives[0].destination}, p.zone, p.style, ended)
	return result, true
}

func findMapDrive(ctx context.Context, db *sql.DB, carID int, since, until time.Time) (*historicalDrive, error) {
	rows, err := db.QueryContext(ctx, `
SELECT id, car_id, start_date, end_date,
       start_address_id, end_address_id, start_geofence_id, end_geofence_id
FROM drives
WHERE car_id = COALESCE(NULLIF($1::int, 0), (SELECT min(id) FROM cars HAVING count(*) = 1))
  AND start_date BETWEEN $2::timestamp AND $3::timestamp
  AND (end_date IS NULL OR end_date > start_date)
ORDER BY start_date, id
LIMIT 2`, carID, since.UTC(), until.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var d historicalDrive
	var end sql.NullTime
	if err := rows.Scan(&d.id, &d.carID, &d.start, &end, &d.startAddress, &d.endAddress, &d.startGeofence, &d.endGeofence); err != nil {
		return nil, err
	}
	d.end = end.Time
	if rows.Next() {
		return nil, nil
	}
	return &d, rows.Err()
}
