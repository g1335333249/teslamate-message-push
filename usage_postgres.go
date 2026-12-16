package main

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"
)

type vehicleUsage struct {
	homeEstimate                                        estimateTotal
	insights                                            []cardElement
	id                                                  int
	name                                                string
	drives, distanceDrives, energyDrives                int
	distanceKM, drivingSeconds                          float64
	drivingKWh, energyDistanceKM, energyWithDistanceKWh float64
	charges, energyCharges                              int
	chargedKWh                                          float64
	costCharges                                         int
	chargeCost                                          float64
	sentryDrain, standbyDrain                           parkingDrainTotal
	chargingKinds                                       []chargeGroup
	battery                                             *batteryUsage
}

func openTeslaMateDB(dsn string) (*sql.DB, error) {
	connector, err := pq.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid TESLAMATE_DATABASE_URL")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return db, nil
}

func readVehicleUsage(ctx context.Context, db *sql.DB, window reportWindow, selected map[int]bool) ([]vehicleUsage, error) {
	defer timedQuery(time.Now())
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, usageSQL, window.start.UTC(), window.end.UTC(), sqlIDs(selected))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []vehicleUsage
	for rows.Next() {
		var row vehicleUsage
		if err := rows.Scan(&row.id, &row.name, &row.drives, &row.distanceDrives, &row.distanceKM, &row.drivingSeconds,
			&row.energyDrives, &row.drivingKWh, &row.energyDistanceKM, &row.energyWithDistanceKWh,
			&row.charges, &row.energyCharges, &row.chargedKWh, &row.costCharges, &row.chargeCost); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, tx.Commit()
}

func sqlIDs(selected map[int]bool) pq.Int64Array {
	var ids pq.Int64Array
	for id := range selected {
		ids = append(ids, int64(id))
	}
	return ids
}

func addChargeDetails(ctx context.Context, db *sql.DB, carID int, summary *chargeSummary) error {
	var started any
	if !summary.start.IsZero() {
		started = summary.start.UTC()
	}
	var from, to sql.Null[int]
	var added, cost, used sql.Null[float64]
	var startRange, endRange sql.NullFloat64
	var startedAt, endedAt time.Time
	var seconds float64
	err := db.QueryRowContext(ctx, `
SELECT id,geofence_id,start_battery_level, end_battery_level, charge_energy_added, cost,charge_energy_used,
       start_rated_range_km, end_rated_range_km, start_date, end_date,
       extract(epoch FROM end_date - start_date)::double precision
FROM charging_processes
WHERE car_id = $1
  AND end_date BETWEEN $2::timestamp - interval '45 seconds' AND $2::timestamp + interval '5 seconds'
  AND ($3::timestamp IS NULL OR start_date BETWEEN $3::timestamp - interval '45 seconds' AND $3::timestamp + interval '5 seconds')
ORDER BY abs(extract(epoch FROM end_date - $2::timestamp)), id DESC
LIMIT 1`, carID, summary.end.UTC(), started).Scan(&summary.id, &summary.fence, &from, &to, &added, &cost, &used, &startRange, &endRange, &startedAt, &endedAt, &seconds)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if from.Valid {
		summary.from = &from.V
	}
	if to.Valid {
		summary.to = &to.V
	}
	if added.Valid && added.V >= 0 {
		summary.added = &added.V
	}
	if used.Valid {
		summary.used = &used.V
	}
	if cost.Valid {
		summary.cost = &cost.V
	}
	if validTripMetric(startRange) {
		summary.startRangeKM = &startRange.Float64
	}
	if validTripMetric(endRange) {
		summary.endRangeKM = &endRange.Float64
	}
	summary.start, summary.end = startedAt, endedAt
	if seconds > 0 {
		summary.duration = time.Duration(seconds * float64(time.Second))
	}
	return nil
}

const completedDriveEnergySQL = `CASE WHEN c.efficiency > 0 THEN c.efficiency *
    CASE WHEN b.range_kind = 'ideal' THEN d.start_ideal_range_km - d.end_ideal_range_km
         ELSE d.start_rated_range_km - d.end_rated_range_km END
  END`

// TeslaMate stores its timestamps in UTC. Completed sessions use stored totals;
// for ongoing sessions only data observed up through the window end is available.
const usageSQL = `
WITH bounds AS (
  SELECT $1::timestamp AS lo, $2::timestamp AS hi,
         coalesce((SELECT preferred_range::text FROM settings LIMIT 1), 'rated') AS range_kind
), selected_cars AS (
  SELECT id, name, efficiency
  FROM cars
  WHERE $3::int[] IS NULL OR id = ANY($3)
), drive_samples AS (
  SELECT d.car_id, d.start_date AS starts, coalesce(d.end_date, last_position.date) AS ends,
         CASE WHEN d.end_date IS NULL
              THEN last_position.odometer - first_position.odometer ELSE d.distance END AS km,
         CASE WHEN d.end_date IS NOT NULL THEN ` + completedDriveEnergySQL + `
           WHEN c.efficiency > 0 THEN c.efficiency *
             CASE WHEN b.range_kind = 'ideal' THEN first_position.ideal_battery_range_km - last_position.ideal_battery_range_km
                  ELSE first_position.rated_battery_range_km - last_position.rated_battery_range_km END
         END AS kwh
  FROM drives d
  JOIN selected_cars c ON c.id = d.car_id
  CROSS JOIN bounds b
  LEFT JOIN LATERAL (
    SELECT p.odometer, p.rated_battery_range_km, p.ideal_battery_range_km
    FROM positions p
    WHERE d.end_date IS NULL AND p.drive_id = d.id AND p.date <= b.hi
    ORDER BY p.date ASC, p.id ASC LIMIT 1
  ) first_position ON true
  LEFT JOIN LATERAL (
    SELECT p.date, p.odometer, p.rated_battery_range_km, p.ideal_battery_range_km
    FROM positions p
    WHERE d.end_date IS NULL AND p.drive_id = d.id AND p.date <= b.hi
    ORDER BY p.date DESC, p.id DESC LIMIT 1
  ) last_position ON true
  WHERE d.start_date < b.hi AND (d.end_date > b.lo OR d.end_date IS NULL)
), charge_samples AS (
  SELECT cp.car_id, cp.start_date AS starts, coalesce(cp.end_date, last_charge.date) AS ends,
         CASE WHEN cp.end_date IS NULL
              THEN last_charge.charge_energy_added - first_charge.charge_energy_added
              ELSE cp.charge_energy_added END AS kwh,
         CASE WHEN cp.end_date IS NOT NULL THEN cp.cost END AS cost
  FROM charging_processes cp
  JOIN selected_cars c ON c.id = cp.car_id
  CROSS JOIN bounds b
  LEFT JOIN LATERAL (
    SELECT ch.charge_energy_added
    FROM charges ch
    WHERE cp.end_date IS NULL AND ch.charging_process_id = cp.id AND ch.date <= b.hi
    ORDER BY ch.date ASC, ch.id ASC LIMIT 1
  ) first_charge ON true
  LEFT JOIN LATERAL (
    SELECT ch.date, ch.charge_energy_added
    FROM charges ch
    WHERE cp.end_date IS NULL AND ch.charging_process_id = cp.id AND ch.date <= b.hi
    ORDER BY ch.date DESC, ch.id DESC LIMIT 1
  ) last_charge ON true
  WHERE cp.start_date < b.hi AND (cp.end_date > b.lo OR cp.end_date IS NULL)
), drive_parts AS (
  SELECT car_id, CASE WHEN km >= 0 THEN km END AS km, kwh,
         extract(epoch FROM least(ends, hi) - greatest(starts, lo)) AS seconds,
         extract(epoch FROM ends - starts) AS session_seconds
  FROM drive_samples CROSS JOIN bounds
  WHERE ends > starts AND ends > lo
), charge_parts AS (
  SELECT car_id, CASE WHEN kwh >= 0 THEN kwh END AS kwh, cost,
         extract(epoch FROM least(ends, hi) - greatest(starts, lo)) / extract(epoch FROM ends - starts) AS portion
  FROM charge_samples CROSS JOIN bounds
  WHERE ends > starts AND ends > lo
), driving AS (
  SELECT car_id, count(*) AS count, count(km) AS distance_count, sum(km * seconds / session_seconds) AS km, sum(seconds) AS seconds,
         count(kwh) AS energy_count, sum(kwh * seconds / session_seconds) AS kwh,
         sum(km * seconds / session_seconds) FILTER (WHERE kwh IS NOT NULL AND km > 0) AS energy_km,
         sum(kwh * seconds / session_seconds) FILTER (WHERE km > 0) AS energy_with_km
  FROM drive_parts GROUP BY car_id
), charging AS (
  SELECT car_id, count(*) AS count, count(kwh) AS energy_count, sum(kwh * portion) AS kwh,
         count(cost) AS cost_count, sum(cost * portion) AS cost
  FROM charge_parts GROUP BY car_id
)
SELECT c.id, coalesce(c.name, ''),
       coalesce(d.count, 0), coalesce(d.distance_count, 0), coalesce(d.km, 0)::double precision, coalesce(d.seconds, 0)::double precision,
       coalesce(d.energy_count, 0), coalesce(d.kwh, 0)::double precision, coalesce(d.energy_km, 0)::double precision,
       coalesce(d.energy_with_km, 0)::double precision,
       coalesce(ch.count, 0), coalesce(ch.energy_count, 0), coalesce(ch.kwh, 0)::double precision,
       coalesce(ch.cost_count, 0), coalesce(ch.cost, 0)::double precision
FROM selected_cars c
LEFT JOIN driving d ON c.id = d.car_id
LEFT JOIN charging ch ON c.id = ch.car_id
ORDER BY c.id
`
