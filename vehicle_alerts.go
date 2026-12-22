package main

import (
	"database/sql"
	"math"
	"strconv"
	"strings"
	"time"
)

const vehicleAlertGrace = 3 * time.Second

var parkingSensors = []struct {
	topic, label string
	unsafe       bool
}{
	{"locked", "车辆未锁", false},
	{"doors_open", "车门未关", true},
	{"windows_open", "车窗未关", true},
	{"trunk_open", "后备厢未关", true},
	{"frunk_open", "前备厢未关", true},
	{"driver_front_door_open", "左前门未关", true}, {"driver_rear_door_open", "左后门未关", true},
	{"passenger_front_door_open", "右前门未关", true}, {"passenger_rear_door_open", "右后门未关", true},
	{"driver_front_window_open", "左前窗未关", true}, {"driver_rear_window_open", "左后窗未关", true},
	{"passenger_front_window_open", "右前窗未关", true}, {"passenger_rear_window_open", "右后窗未关", true},
}

type parkingWatch struct {
	sensors     map[string]bool
	userPresent bool
	due         time.Time
	notified    bool
}

func parked(state string) bool {
	switch state {
	case "online", "asleep", "suspended", "charging":
		return true
	default:
		return false
	}
}

func (p *parkingWatch) updateState(previous, state string, retained bool, now time.Time, delay time.Duration) {
	switch {
	case state == "driving":
		p.notified = false
		p.due = time.Time{}
	case !parked(state):
		p.due = time.Time{}
	case previous == "driving" && !retained && !p.userPresent:
		p.due = now.Add(delay)
	}
}

func (p *parkingWatch) apply(field, value, state string, retained bool, now time.Time, delay time.Duration) {

	known := value == "true" || value == "false"
	var changed bool
	if field == "is_user_present" {
		changed = p.userPresent && value == "false"
		p.userPresent = value == "true"
	} else if !known {
		delete(p.sensors, field)
	} else {
		if p.sensors == nil {
			p.sensors = make(map[string]bool)
		}
		previous, hadValue := p.sensors[field]
		p.sensors[field] = value == "true"
		changed = !hadValue || previous != p.sensors[field]
	}
	if p.userPresent {
		p.due = time.Time{}
	}
	if delay > 0 && !retained && changed && parked(state) && !p.userPresent && !p.notified && p.due.IsZero() && len(p.issues()) > 0 {
		p.due = now.Add(delay)
	}
}

func (p *parkingWatch) issues() (issues []string) {
	details := make(map[string]bool)
	for topic, open := range p.sensors {
		if open && strings.HasSuffix(topic, "_door_open") {
			details["doors_open"] = true
		}
		if open && strings.HasSuffix(topic, "_window_open") {
			details["windows_open"] = true
		}
	}
	for _, sensor := range parkingSensors {
		if details[sensor.topic] {
			continue
		}
		if value, known := p.sensors[sensor.topic]; known && value == sensor.unsafe {
			issues = append(issues, sensor.label)
		}
	}
	return issues
}

func (p *parkingWatch) notice(state string, now time.Time) []string {
	if p.notified || p.userPresent || !parked(state) || p.due.IsZero() || now.Before(p.due) {
		return nil
	}
	p.due = time.Time{}
	issues := p.issues()
	p.notified = len(issues) > 0
	return issues
}

var tireWheels = []struct{ key, name string }{
	{"fl", "左前轮"}, {"fr", "右前轮"}, {"rl", "左后轮"}, {"rr", "右后轮"},
}

type tireAlert struct {
	wheel    string
	pressure *float64
}

type tireReading struct {
	at       time.Time
	pressure *float64
	warning  bool
	pending  bool
}

type tireWatch struct {
	wheels [4]tireReading
	due    time.Time
}

func (t *tireWatch) apply(field, value string, retained bool, now time.Time) {
	for i, wheel := range tireWheels {
		reading := &t.wheels[i]
		switch field {
		case "tpms_pressure_" + wheel.key:
			reading.pressure = nonnegativeReading(value)
			reading.at = time.Time{}
			if !retained && reading.pressure != nil {
				reading.at = now
			}
			if reading.pressure != nil && *reading.pressure == 0 {
				reading.pressure = nil
			}
			return
		case "tpms_soft_warning_" + wheel.key:
			switch value {
			case "true":
				if !retained && !reading.warning {
					reading.pending = true
					if t.due.IsZero() {
						t.due = now.Add(vehicleAlertGrace)
					}
				}
				reading.warning = true
			case "false":
				reading.warning, reading.pending = false, false
			default:
				reading.pending = false
			}
			return
		}
	}
}

func (t *tireWatch) notices(now time.Time) (alerts []tireAlert) {
	if t.due.IsZero() || now.Before(t.due) {
		return nil
	}
	t.due = time.Time{}
	for i, reading := range t.wheels {
		if reading.pending {
			t.wheels[i].pending = false
			alerts = append(alerts, tireAlert{wheel: tireWheels[i].name, pressure: reading.pressure})
		}
	}
	return alerts
}

type geofenceAlert struct {
	left, arrived string
}

type chargeSummary struct {
	id                        int
	fence                     sql.NullInt64
	analysis                  *chargeAnalysis
	estimated                 bool
	start, end                time.Time
	from, to, target          *int
	startRangeKM, endRangeKM  *float64
	added, cost, used         *float64
	duration                  time.Duration
	status                    string
	futureSchedule, unplugged bool
}

func (c *chargeSummary) reachedTarget() bool {
	return c.status == "Complete" || (c.to != nil && c.target != nil && *c.to >= *c.target)
}

func (c *chargeSummary) interrupted() bool {
	if c.reachedTarget() || c.futureSchedule || c.unplugged {
		return false
	}
	return c.status == "NoPower" || (c.status == "Stopped" && c.to != nil && c.target != nil)
}

type chargeWatch struct {
	started, ended            time.Time
	from, target              *int
	startRangeKM              *float64
	energyAt                  time.Time
	energy                    *float64
	first, peak               *float64
	plugged                   *bool
	schedule                  time.Time
	status                    string
	statusAt                  time.Time
	powerKW, voltage, current *float64
	powerAt                   time.Time
	finishEstimate            time.Time
}

func (c *chargeWatch) apply(field, value string, retained bool, now time.Time) {
	switch field {
	case "charging_state":
		c.status = value
		c.statusAt = time.Time{}
		if !retained {
			c.statusAt = now
		}
	case "charge_limit_soc":
		c.target = nil
		if target, err := strconv.Atoi(value); err == nil && target > 0 && target <= 100 {
			c.target = &target
		}
	case "charge_energy_added":
		c.energy = nonnegativeReading(value)
		c.energyAt = time.Time{}
		if retained || c.energy == nil {
			return
		}
		c.energyAt = now
		if !c.started.IsZero() {
			c.addEnergySample(c.energy)
		}
	case "plugged_in":
		c.plugged = nil
		if value == "true" || value == "false" {
			plugged := value == "true"
			c.plugged = &plugged
		}
	case "scheduled_charging_start_time":
		c.schedule, _ = time.Parse(time.RFC3339Nano, value)
	case "charger_voltage":
		c.voltage = nonnegativeReading(value)
	case "charger_actual_current":
		c.current = nonnegativeReading(value)
	case "charger_power":
		c.powerKW = nonnegativeReading(value)
		c.powerAt = time.Time{}
		if !retained && c.powerKW != nil {
			c.powerAt = now
		}
	case "time_to_full_charge":
		c.finishEstimate = time.Time{}
		if hours := nonnegativeReading(value); !retained && hours != nil && *hours > 0 && *hours <= 168 {
			c.finishEstimate = now.Add(time.Duration(*hours * float64(time.Hour)))
		}
	}
}

func (c *chargeWatch) start(now time.Time, battery *int, ratedRangeKM *float64) {
	c.started, c.from = now, battery
	c.startRangeKM = ratedRangeKM
	c.first, c.peak = nil, nil
	if c.energy != nil && !c.energyAt.Before(now.Add(-vehicleAlertGrace)) {
		c.addEnergySample(c.energy)
	}
}

func (c *chargeWatch) addEnergySample(sample *float64) {
	if c.first == nil {
		c.first, c.peak = sample, sample
	} else if *sample > *c.peak {
		c.peak = sample
	} else if *sample == 0 && *c.peak == *c.first {
		// A new session can reset the previous cumulative counter.
		c.first, c.peak = sample, sample
	}
}

func (c *chargeWatch) finish(now time.Time) {
	c.ended = now
}

func (c *chargeWatch) endedEvent(car *vehicle) *event {
	if c.ended.IsZero() {
		return nil
	}
	summary := chargeSummary{
		start: c.started, end: c.ended, from: c.from, to: car.battery, target: c.target,
		startRangeKM: c.startRangeKM, endRangeKM: car.ratedRangeKM,
		futureSchedule: c.schedule.After(c.ended), unplugged: c.plugged != nil && !*c.plugged,
	}
	// The detailed and general states can be delivered in either order.
	if !c.statusAt.Before(c.ended.Add(-2 * vehicleAlertGrace)) {
		summary.status = c.status
	}
	if !c.started.IsZero() {
		summary.duration = c.ended.Sub(c.started)
	}
	if c.first != nil && *c.peak > *c.first {
		added := *c.peak - *c.first
		summary.added = &added
	}
	c.started, c.ended = time.Time{}, time.Time{}
	c.from, c.first, c.peak = nil, nil, nil
	c.startRangeKM = nil
	return &event{kind: chargeEnd, carID: car.id, carName: car.name, battery: car.battery, charge: &summary}
}

func nonnegativeReading(value string) *float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return nil
	}
	return &n
}
