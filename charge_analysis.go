package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"
)

type tariffSchedule []struct {
	minute int
	rate   float64
}

func parseTariff(raw string) (tariffSchedule, error) {
	var out tariffSchedule
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	for entry := range strings.SplitSeq(raw, ",") {
		clock, price, _ := strings.Cut(strings.TrimSpace(entry), "=")
		at, err := time.Parse("15:04", clock)
		value, e := strconv.ParseFloat(price, 64)
		m := at.Hour()*60 + at.Minute()
		if err != nil || e != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || len(out) == 0 && m != 0 || len(out) > 0 && out[len(out)-1].minute >= m {
			return nil, fmt.Errorf("HOME_CHARGE_TARIFF must start at 00:00 with ascending HH:MM=price entries")
		}
		out = append(out, struct {
			minute int
			rate   float64
		}{m, value})
	}
	return out, nil
}

// Integrate each meter increment across local tariff changes, including midnight.
func (t tariffSchedule) cost(start, end time.Time, kwh float64) float64 {
	if !end.After(start) || kwh <= 0 || len(t) == 0 {
		return 0
	}
	duration := end.Sub(start)
	var total float64
	for at := start; at.Before(end); {
		minute := at.Hour()*60 + at.Minute()
		price := t[0].rate
		next := midnight(at).AddDate(0, 0, 1)
		for _, band := range t {
			if band.minute <= minute {
				price = band.rate
				continue
			}
			next = time.Date(at.Year(), at.Month(), at.Day(), band.minute/60, band.minute%60, 0, 0, at.Location())
			break
		}
		if !next.After(at) {
			next = at.Add(time.Minute)
		}
		next = minTime(next, end)
		total += kwh * price * float64(next.Sub(at)) / float64(duration)
		at = next
	}
	return total
}

type chargePoint struct {
	At      time.Time
	Level   *int
	KW, KWh *float64
}
type chargeAnalysis struct {
	curve       []float64
	peak        float64
	bands       [5]float64
	hours       [5]float64
	tenToEighty time.Duration
	cost, added float64
}

func profileCharge(samples []chargePoint, t tariffSchedule, zone *time.Location) *chargeAnalysis {
	if len(samples) < 2 {
		return nil
	}
	if zone == nil {
		zone = time.UTC
	}
	a := &chargeAnalysis{}
	var ten time.Time
	var meter *chargePoint
	for i := range samples {
		p := &samples[i]
		if p.Level != nil {
			if *p.Level == 10 && ten.IsZero() {
				ten = p.At
			}
			if *p.Level >= 80 && !ten.IsZero() && a.tenToEighty == 0 {
				a.tenToEighty = p.At.Sub(ten)
			}
		}
		if p.KWh != nil {
			if meter != nil && p.At.After(meter.At) {
				delta := *p.KWh - *meter.KWh
				if delta > 0 {
					a.cost += t.cost(meter.At.In(zone), p.At.In(zone), delta)
					a.added += delta
				}
			}
			meter = p
		}
		if p.KW == nil || *p.KW < 0 || math.IsNaN(*p.KW) || math.IsInf(*p.KW, 0) {
			continue
		}
		a.peak = max(a.peak, *p.KW)
		a.curve = append(a.curve, *p.KW)
		if i+1 < len(samples) && p.Level != nil && *p.Level >= 0 && *p.Level <= 100 {
			dur := samples[i+1].At.Sub(p.At)
			if dur > 0 && dur <= 10*time.Minute {
				band := min(4, *p.Level/20)
				a.bands[band] += *p.KW * dur.Hours()
				a.hours[band] += dur.Hours()
			}
		}
	}
	return a
}
func (a *chargeAnalysis) appendTo(card *feishuCard) {
	var text []string
	if a.peak > 0 {
		points := make([]float64, min(24, len(a.curve)))
		for i, v := range a.curve {
			j := i * len(points) / len(a.curve)
			points[j] = max(points[j], v)
		}
		text = append(text, fmt.Sprintf("**充电功率**　峰值 %.1f kW\n%s", a.peak, sparkline(points)))
	}
	if a.tenToEighty > 0 {
		text = append(text, "10% → 80%　"+durationLabel(a.tenToEighty))
	}
	var bands []string
	for i, h := range a.hours {
		if h > 0 {
			bands = append(bands, fmt.Sprintf("%d–%d%% %.1f", 20*i, 20*i+20, a.bands[i]/h))
		}
	}
	if len(bands) > 0 {
		text = append(text, "平均功率（kW）　"+strings.Join(bands, " · "))
	}
	if len(text) > 0 {
		card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: strings.Join(text, "\n")})
	}
}

func analyzeCharge(ctx context.Context, db *sql.DB, s *chargeSummary, cfg config) {
	if s.id == 0 {
		return
	}
	rows, err := db.QueryContext(ctx, "SELECT date,battery_level,charger_power,charge_energy_added FROM charges WHERE charging_process_id=$1 AND date BETWEEN $2 AND $3 ORDER BY date,id", s.id, s.start.UTC(), s.end.UTC())
	if err != nil {
		log.Printf("charge profile: %v", err)
		return
	}
	defer rows.Close()
	var samples []chargePoint
	for rows.Next() {
		var p chargePoint
		if err = rows.Scan(&p.At, &p.Level, &p.KW, &p.KWh); err != nil {
			return
		}
		samples = append(samples, p)
	}
	if rows.Err() != nil {
		return
	}
	a := profileCharge(samples, cfg.tariff, cfg.reportZone)
	s.analysis = a
	if s.cost == nil && s.fence.Valid && cfg.homeChargingIDs[int(s.fence.Int64)] && len(cfg.tariff) > 0 {
		if amount, ok := tariffAmount(a, s.added, s.used); ok {
			s.cost = &amount
			s.estimated = true
		}
	}
}
func tariffAmount(a *chargeAnalysis, added, used *float64) (float64, bool) {
	if a == nil || a.added <= 0 {
		return 0, false
	}
	amount := a.added
	if added != nil && *added > 0 {
		if a.added < .9*(*added) || a.added > 1.1*(*added) {
			return 0, false
		}
		amount = *added
	}
	if used != nil && *used >= amount {
		amount = *used
	}
	return amount * a.cost / a.added, true
}

type chargingAlerts struct {
	active   bool
	last     *int
	notified map[int]bool
	finished time.Time
	reminded bool
}

func (c *vehicle) observeCharge(field string, retained bool, cfg config, now time.Time) []event {
	a := &c.chargingAlerts
	if field == "plugged_in" && c.charge.plugged != nil && !*c.charge.plugged || field == "state" && c.state == "driving" {
		*a = chargingAlerts{}
		return nil
	}
	if field == "state" {
		if c.state == "charging" && !a.active {
			*a = chargingAlerts{active: true, last: c.battery, notified: map[int]bool{}}
		}
		a.active = c.state == "charging"
	}
	if field == "charging_state" {
		if c.charge.status == "Complete" && !retained && a.finished.IsZero() {
			a.finished = now
		}
		if c.charge.status == "Charging" && !a.finished.IsZero() {
			*a = chargingAlerts{active: c.state == "charging", last: c.battery, notified: map[int]bool{}}
		}
		if c.charge.status == "Disconnected" {
			*a = chargingAlerts{}
		}
	}
	if field != "battery_level" || c.battery == nil {
		return nil
	}
	old := a.last
	a.last = c.battery
	if retained || old == nil || c.offline || !a.active || a.notified == nil {
		return nil
	}
	var crossed []string
	for i := *old + 1; i <= *c.battery; i++ {
		if cfg.chargeLevels[i] && !a.notified[i] {
			a.notified[i] = true
			crossed = append(crossed, fmt.Sprintf("%d%%", i))
		}
	}
	if len(crossed) == 0 {
		return nil
	}
	return []event{c.chargeNotice(chargeLevel, "充电已达到 "+strings.Join(crossed, "、"), now.In(cfg.reportZone))}
}
func (c *vehicle) chargeNotice(kind, msg string, now time.Time) event {
	e := event{kind: kind, carID: c.id, carName: c.name, battery: c.battery, ratedRangeKM: c.ratedRangeKM}
	card := formatVehicleAlert(e)
	card.Header.Title = *plain("TeslaMate · " + msg)
	if kind == unplugReminder {
		card.Header.Template = "orange"
	} else {
		card.Header.Template = "green"
	}
	card.Elements = append(card.Elements, cardNote(now.Format("01-02 15:04:05")))
	e.custom = &card
	return e
}
func (c *vehicle) unplugNotice(cfg config, now time.Time) *event {
	a := &c.chargingAlerts
	if cfg.unplugDelay == 0 || a.finished.IsZero() || a.reminded || now.Sub(a.finished) < cfg.unplugDelay || c.offline || c.charge.plugged == nil || !*c.charge.plugged || c.charge.status != "Complete" {
		return nil
	}
	a.reminded = true
	e := c.chargeNotice(unplugReminder, "充电完成 "+durationLabel(now.Sub(a.finished))+"，尚未拔枪", now.In(cfg.reportZone))
	return &e
}
