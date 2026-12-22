package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Power is the signed mean kW over the interval ending at this sample.
type tripPoint struct {
	At        int64      `json:"t"`
	Point     [2]float64 `json:"p"`
	Speed     *float64   `json:"s,omitempty"`
	Alt       *float64   `json:"a,omitempty"`
	Battery   *int       `json:"b,omitempty"`
	Range     *float64   `json:"r,omitempty"`
	Heading   *float64   `json:"h,omitempty"`
	Power     *float64   `json:"w,omitempty"`
	Gap       bool       `json:"gap,omitempty"`
	Recovered float64    `json:"regen,omitempty"`
}

func (c *vehicle) pointReading() tripPoint {
	return tripPoint{Speed: c.telemetry.speed, Alt: c.telemetry.elevation, Battery: c.battery, Range: c.ratedRangeKM, Heading: c.telemetry.heading}
}
func (r tripMap) insightElements() []cardElement {
	var idle, coverage time.Duration
	var regen, net float64
	for i, s := range r.series {
		if i == 0 || s.Gap {
			continue
		}
		prev := r.series[i-1]
		d := time.Duration(s.At-prev.At) * time.Millisecond
		if d <= 0 || d > maxGPSGap {
			continue
		}
		if s.Speed != nil && prev.Speed != nil && *s.Speed < 1 && *prev.Speed < 1 {
			idle += d
		}
		if s.Power != nil {
			coverage += d
			net += *s.Power * d.Hours()
			regen += s.Recovered / 1000
		}
	}
	var lines []string
	if r.hasCompleteGPS() && coverage >= r.ended.Sub(r.started)*9/10 && net+regen > 0 {
		lines = append(lines, fmt.Sprintf("估算回收 %.2f kWh · 占放电量 %.1f%%", regen, 100*regen/(net+regen)))
	}
	if idle >= time.Second {
		lines = append(lines, "观测到静止 "+durationLabel(idle))
	}
	if r.comparison != "" {
		lines = append(lines, r.comparison)
	}
	if len(lines) == 0 {
		return nil
	}
	return []cardElement{{Tag: "markdown", Content: "**驾驶分析**\n" + strings.Join(lines, "\n")}}
}

func placeKey(fence, address sql.NullInt64) string {
	if fence.Valid {
		return fmt.Sprintf("f%d", fence.Int64)
	}
	if address.Valid {
		return fmt.Sprintf("a%d", address.Int64)
	}
	return ""
}
func routeIdentity(d historicalDrive) string {
	a, b := placeKey(d.startGeofence, d.startAddress), placeKey(d.endGeofence, d.endAddress)
	if a == "" || b == "" || a == b {
		return ""
	}
	return a + "-" + b
}

type routeMean struct {
	Count                           int
	Minutes, Speed                  float64
	Energy, Efficiency, Achievement *float64
}

func compareDrive(ctx context.Context, db *sql.DB, id int, m *tripMetrics, output ...*routeMean) string {
	w := reportWindow{start: m.startAt.AddDate(0, 0, -90), end: m.endAt}
	data, err := readSamples(ctx, db, w, map[int]bool{id: true}, false, false)
	if err != nil {
		return ""
	}
	var current driveSample
	for _, d := range data[id] {
		if d.id == m.driveID {
			current = d
			break
		}
	}
	if current.id == 0 {
		return ""
	}
	key := routeIdentity(current.historicalDrive)
	var matched []historicalDrive
	var month driveTotals
	cutoff := m.startAt.AddDate(0, 0, -30)
	for _, d := range data[id] {
		if d.end.After(m.startAt) {
			continue
		}
		month.add(d, cutoff, m.startAt)
		if key != "" && key == routeIdentity(d.historicalDrive) {
			matched = append(matched, d.historicalDrive)
		}
	}
	var lines []string
	if current.energy.Valid && current.distance.Float64 > 0 && month.pairedEnergy > 0 && month.pairedKM > 0 {
		delta := 100 * (current.energy.Float64/current.distance.Float64*month.pairedKM/month.pairedEnergy - 1)
		lines = append(lines, fmt.Sprintf("较此前 30 天平均能耗 %+.1f%%", delta))
	}
	if len(matched) > 0 {
		matched = matched[max(0, len(matched)-12):]
		var duration time.Duration
		var hist driveTotals
		var dist, loss float64
		_ = loadDriveTraces(ctx, db, matched)
		for _, d := range matched {
			duration += d.end.Sub(d.start)
			hist.add(driveSample{historicalDrive: d}, d.start, d.end)
			if d.route.hasCompleteGPS() && d.dropKM >= .1 {
				var km float64
				for _, l := range d.route.legs {
					km += l.km
				}
				if km > 0 {
					dist += km
					loss += d.dropKM
				}
			}
		}
		avg := duration / time.Duration(len(matched))
		if len(output) > 0 {
			r := output[0]
			r.Count = len(matched)
			r.Minutes = avg.Minutes()
			if duration > 0 {
				r.Speed = hist.km / duration.Hours()
			}
			if hist.pairedKM > 0 {
				x := 1000 * hist.pairedEnergy / hist.pairedKM
				r.Efficiency = &x
			}
			if hist.pairedKM == hist.km && hist.km > 0 {
				x := hist.pairedEnergy / float64(r.Count)
				r.Energy = &x
			}
			if loss > 0 {
				x := 100 * dist / loss
				r.Achievement = &x
			}
		}
		delta := m.endAt.Sub(m.startAt) - avg
		lines = append(lines, fmt.Sprintf("同向路线近 %d 次 · 平均 %s · 本次 %+.1f 分钟", len(matched), durationLabel(avg), delta.Minutes()))
		var fields []string
		if hist.pairedKM > 0 {
			fields = append(fields, fmt.Sprintf("%.0f Wh/km", 1000*hist.pairedEnergy/hist.pairedKM))
		}
		if loss > 0 {
			fields = append(fields, fmt.Sprintf("达成率 %.2f%%", 100*dist/loss))
		}
		if len(fields) > 0 {
			lines = append(lines, "路线历史平均 "+strings.Join(fields, " · "))
		}
	}
	return strings.Join(lines, "\n")
}
