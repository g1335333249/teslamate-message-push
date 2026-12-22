package main

import (
	"context"
	"database/sql"
	"math"
	"time"
)

type chargeTrace struct {
	Points  [][2]float64
	Bands   [5]*float64
	Minutes *float64
}

// A zero session requests the open charging process. Use elapsed time rather
// than sample index so two sessions align even at different sampling rates.
func loadChargeTrace(ctx context.Context, db *sql.DB, id, session int, zone *time.Location) (chargeTrace, error) {
	result := chargeTrace{Points: [][2]float64{}}
	rows, err := db.QueryContext(ctx, `SELECT date,battery_level,charger_power,charge_energy_added
 FROM charges WHERE charging_process_id=(SELECT id FROM charging_processes
 WHERE car_id=$1 AND (($2::int=0 AND end_date IS NULL) OR id=$2)
 ORDER BY start_date DESC,id DESC LIMIT 1) ORDER BY date,id`, id, session)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	var samples []chargePoint
	for rows.Next() {
		var p chargePoint
		if err = rows.Scan(&p.At, &p.Level, &p.KW, &p.KWh); err != nil {
			return result, err
		}
		samples = append(samples, p)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if a := profileCharge(samples, nil, zone); a != nil {
		for i, h := range a.hours {
			if h > 0 {
				x := a.bands[i] / h
				result.Bands[i] = &x
			}
		}
		if a.tenToEighty > 0 {
			x := a.tenToEighty.Minutes()
			result.Minutes = &x
		}
	}
	// Retain the highest observed power in each display bucket.
	stride := (len(samples) + 479) / 480
	for i := 0; i < len(samples); i += stride {
		var best [2]float64
		best[1] = -1
		for _, p := range samples[i:min(i+stride, len(samples))] {
			if p.KW != nil && *p.KW >= 0 && !math.IsInf(*p.KW, 0) && *p.KW > best[1] {
				best = [2]float64{p.At.Sub(samples[0].At).Minutes(), *p.KW}
			}
		}
		if best[1] >= 0 {
			result.Points = append(result.Points, best)
		}
	}
	return result, nil
}

type batteryLab struct {
	Start, End, Loss, MinRange, MaxRange, HighHours, LowHours *float64
	Count                                                     int
	Source                                                    string
}

func labSummary(ctx context.Context, db *sql.DB, id int, w reportWindow, b batteryUsage) batteryLab {
	l := batteryLab{Count: b.capacitySamples, Source: b.baselineSource}
	_ = db.QueryRowContext(ctx, `SELECT avg(start_battery_level),avg(end_battery_level),
 sum(charge_energy_used-charge_energy_added) FILTER (WHERE charge_energy_used>=charge_energy_added AND charge_energy_added>0)
 FROM charging_processes WHERE car_id=$1 AND end_date>start_date AND end_date>=$2 AND end_date<$3`, id, w.start.UTC(), w.end.UTC()).Scan(&l.Start, &l.End, &l.Loss)
	_ = db.QueryRowContext(ctx, `SELECT min(x.km),max(x.km) FROM cars s CROSS JOIN LATERAL (`+capacitySamplesSQL+`
 AND cp.end_date<$2) x WHERE s.id=$1`, id, w.end.UTC()).Scan(&l.MinRange, &l.MaxRange)
	// Reject gaps >15 minutes. No extrapolation over sleep or unobserved time.
	_ = db.QueryRowContext(ctx, `WITH observations AS (
 SELECT battery_level,drive_id,lead(drive_id) OVER ordered AS next_drive,
 extract(epoch FROM lead(date) OVER ordered - date)/3600 AS hours
 FROM positions WHERE car_id=$1 AND date>=$2 AND date<$3
 WINDOW ordered AS (ORDER BY date,id))
 SELECT sum(hours) FILTER (WHERE battery_level>=90),sum(hours) FILTER (WHERE battery_level<=20)
 FROM observations WHERE drive_id IS NULL AND next_drive IS NULL AND hours BETWEEN 0 AND 0.25`, id, w.start.UTC(), w.end.UTC()).Scan(&l.HighHours, &l.LowHours)
	return l
}
