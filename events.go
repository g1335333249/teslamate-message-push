package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	driveStart           = "drive_start"
	driveEnd             = "drive_end"
	chargeStart          = "charge_start"
	chargeEnd            = "charge_end"
	chargeInterrupted    = "charge_interrupted"
	chargePowerDrop      = "charge_power_drop"
	lowBattery           = "low_battery"
	navigationLowBattery = "navigation_low_battery"
	chargeLevel          = "charge_level"
	unplugReminder       = "unplug_reminder"
	parkingSummary       = "parking_summary"
	loggerHealth         = "logger_health"
	updateAvailable      = "update_available"
	sentryEnergy         = "sentry_energy"
	standbyDrain         = "standby_drain"
	parkingSafety        = "parking_safety"
	tirePressure         = "tire_pressure"
	geofenceChange       = "geofence"
)

var eventTitles = map[string]string{
	chargeLevel: "充电达到目标提醒", unplugReminder: "充电完成仍未拔枪", parkingSummary: "停车结束总结",
	loggerHealth: "车辆采集异常", driveStart: "行程开始", driveEnd: "行程结束",
	chargeStart: "开始充电", chargeEnd: "充电结束",
	lowBattery: "低电量提醒", updateAvailable: "有软件更新可用",
	sentryEnergy: "哨兵耗电提醒", chargeInterrupted: "充电中断",
	chargePowerDrop: "充电功率持续下降", navigationLowBattery: "导航到达电量偏低",
	standbyDrain:  "停车异常掉电",
	parkingSafety: "停车安全提醒", tirePressure: "胎压异常", geofenceChange: "地点提醒",
}

const ratedRangeTopic = "rated_battery_range_km"

var vehicleTopics = []string{"display_name", "state", "battery_level", ratedRangeTopic, "update_available"}
var tripTopics = []string{"location", "power"}

type event struct {
	custom         *feishuCard
	locationHidden bool
	kind           string
	software       softwareStatus
	recovered      bool
	carID          int
	carName        string
	battery        *int
	ratedRangeKM   *float64
	route          *tripMap
	tripMetrics    *tripMetrics
	sentry         *sentryAlert
	charge         *chargeSummary
	powerDrop      *chargingPowerDrop
	progress       *chargeWatch
	navigation     *activeNavigation
	parking        []string
	tires          []tireAlert
	fence          *geofenceAlert
	observedAt     time.Time
	occurredAt     time.Time
	zone           *time.Location
}

func (e event) vehicleName() string {
	if e.carName == "" {
		return fmt.Sprintf("车辆 #%d", e.carID)
	}
	return e.carName
}

type vehicle struct {
	chargingAlerts  chargingAlerts
	startingCharge  *event
	id              int
	name            string
	state           string
	offline         bool
	telemetry       vehicleTelemetry
	battery         *int
	batteryAt       time.Time
	updateAvailable *bool
	lastFix         *coordinate
	lastPower       string
	lastPowerAt     time.Time
	lastSpeed       *float64
	lastSpeedAt     time.Time
	navigation      *activeNavigation
	navigationAt    time.Time
	navigationAlert *activeNavigation
	ratedRangeKM    *float64
	odometerKM      *float64
	active          *trip
	finishing       *trip
	parking         parkingWatch
	charge          chargeWatch
	powerWatch      chargingPowerWatch
	tires           tireWatch
	geofence        *string
}

type tracker struct {
	cars             map[int]*vehicle
	mapPages         *tripMapPages
	threshold        int
	arrivalThreshold int
	trackTrips       bool
	trackLive        bool
	powerScale       float64
	trackCharges     bool
	trackPowerDrop   bool
	parkingDelay     time.Duration
	geofences        map[string]bool
}

// Retained messages establish the current baseline on initial subscription and reconnect.
func (t *tracker) apply(carID int, field, value string, retained bool, now time.Time) []event {
	car := t.cars[carID]
	if car == nil {
		car = &vehicle{id: carID}
		t.cars[carID] = car
	}

	events := car.tripNotices(now)
	add := func(kind string) {
		events = append(events, event{kind: kind, carID: carID, carName: car.name, battery: car.battery, ratedRangeKM: car.ratedRangeKM, occurredAt: now})
	}
	value = strings.TrimSpace(value)
	tele := &car.telemetry
	if tele.apply(field, value, retained) {
		add(updateAvailable)
		events[len(events)-1].software = tele.software
	}
	if field == "healthy" && (value == "false" || value == "true") {
		healthy := value == "true"
		if !retained && ((!healthy && !tele.healthAlerted) || (healthy && tele.healthAlerted)) {
			add(loggerHealth)
			events[len(events)-1].recovered = healthy
			tele.healthAlerted = !healthy
		}
		tele.healthy = &healthy
	}
	switch field {
	case "display_name":
		car.name = strings.Join(strings.Fields(value), " ")
	case "location":
		if point, ok := parseLocation(value); ok {
			car.lastFix = &point
			tele.fixAt = time.Time{}
			if !retained {
				tele.fixAt = now
			}
			if !retained && car.active != nil {
				car.active.reading = car.pointReading()
				car.active.location(point, now)
				if car.active.live != nil {
					car.active.live.update(car.active.mapSnapshot())
				}
			}
			if !retained && car.finishing != nil && car.active == nil {
				car.finishing.reading = car.pointReading()
				car.finishing.location(point, now)
			}
		}
	case "power":
		if !retained {
			car.lastPower, car.lastPowerAt = value, now
			if car.active != nil {
				car.active.power(value, t.powerScale, now)
			}
		}
	case "state":
		// Ignore unknown or temporarily unavailable readings. They cannot confirm a transition.
		switch value {
		case "online", "asleep", "offline", "suspended", "driving", "charging", "updating":
		default:
			return events
		}
		previous := car.state
		car.offline = value == "offline"
		// TeslaMate also reports offline during a temporary loss of contact mid-drive.
		if value == "offline" && (previous == "driving" || previous == "charging") {
			car.charge.finishEstimate = time.Time{}
			car.powerWatch = chargingPowerWatch{notified: car.powerWatch.notified}
			if car.active != nil {
				tele.speed = nil
				car.active.breakTrace()
				if car.active.live != nil {
					car.active.live.setSpeed(nil)
				}
			}
			return events
		}
		car.state = value
		if value == "driving" {
			tele.parkedAt = time.Time{}
		} else if previous == "driving" && !retained {
			tele.parkedAt = now
		}
		if previous == "driving" && value != "driving" {
			car.navigationAt = time.Time{}
		}
		if value == "driving" && !retained && previous != value && !car.navigationAt.IsZero() && now.Sub(car.navigationAt) <= time.Minute {
			if alert := car.navigationNotice(t.arrivalThreshold, now); alert != nil {
				events = append(events, *alert)
			}
		}
		if value != "charging" {
			car.powerWatch = chargingPowerWatch{}
			if previous == "charging" {
				car.charge.finishEstimate = time.Time{}
			}
		}
		if t.parkingDelay > 0 {
			car.parking.updateState(previous, value, retained, now, t.parkingDelay)
		}
		if t.trackTrips && value == "driving" && car.active == nil {
			var startSpeed *float64
			car.active = &trip{carID: carID, started: now, partial: retained || previous == ""}
			if !car.active.partial {
				car.active.metrics.start = tripReadings{car.battery, car.ratedRangeKM, car.odometerKM}
				if now.Sub(car.lastSpeedAt) <= driveGrace {
					car.active.metrics.maxSpeed = car.lastSpeed
					startSpeed = car.lastSpeed
				}
			}
			car.lastSpeed, car.lastSpeedAt = nil, time.Time{}
			tele.speed = startSpeed
			if !car.active.partial && car.lastFix != nil {
				car.active.reading = car.pointReading()
				car.active.location(*car.lastFix, now)
			}
			if !car.active.partial && now.Sub(car.lastPowerAt) <= driveGrace {
				car.active.power(car.lastPower, t.powerScale, now)
			}
			if t.trackLive {
				car.active.live = &liveTripMap{route: car.active.mapSnapshot(), speed: startSpeed}
				car.active.live.setNavigation(car.navigation)
				if t.mapPages != nil {
					t.mapPages.active.Store(carID, car.active.live)
				}
			}
		}
		if retained && value != "driving" {
			if car.active != nil && car.active.live != nil {
				if t.mapPages != nil {
					t.mapPages.active.CompareAndDelete(carID, car.active.live)
				}
				car.active.live.close(car.active.mapSnapshot())
			}
			car.active = nil
		}
		if t.trackCharges && !retained && value == "charging" && previous != value {
			if pending := car.charge.endedEvent(car); pending != nil {
				events = append(events, *pending)
			}
			car.charge.start(now, car.battery, car.ratedRangeKM)
		}
		if retained || previous == "" || previous == value {
			return events
		}
		switch previous {
		case "driving":
			if car.active != nil && car.active.live != nil && t.mapPages != nil {
				t.mapPages.active.CompareAndDelete(carID, car.active.live)
			}
			if car.active == nil {
				add(driveEnd)
			} else {
				if car.finishing != nil {
					events = append(events, car.finishing.notices(now.Add(driveGrace))...)
				}
				car.active.metrics.end = tripReadings{car.battery, car.ratedRangeKM, car.odometerKM}
				car.active.finish(event{kind: driveEnd, carID: carID, carName: car.name, battery: car.battery}, now)
				car.finishing, car.active = car.active, nil
			}
		case "charging":
			if t.trackCharges {
				car.charge.finish(now)
			} else {
				add(chargeEnd)
			}
		}
		switch value {
		case "driving":
			if car.active == nil {
				add(driveStart)
			} else {
				car.active.startNotice = &event{kind: driveStart, carID: carID, carName: car.name, battery: car.battery, ratedRangeKM: car.ratedRangeKM}
			}
		case "charging":
			add(chargeStart)
			progress := car.charge
			events[len(events)-1].progress = &progress
		}
	case "battery_level":
		level, err := strconv.Atoi(value)
		if err != nil || level < 0 || level > 100 {
			return events
		}
		previous := car.battery
		car.battery = &level
		if !retained {
			car.batteryAt = now
			if ending := car.endingTripMetrics(); ending != nil {
				ending.battery = &level
			}
		} else {
			car.batteryAt = time.Time{}
		}
		if !retained && previous != nil && *previous > t.threshold && level <= t.threshold {
			add(lowBattery)
		}
	case ratedRangeTopic:
		car.ratedRangeKM = nonnegativeReading(value)
		if car.ratedRangeKM != nil && !retained && car.active != nil && car.active.startNotice != nil && car.active.metrics.start.ratedRangeKM == nil {
			car.active.metrics.start.ratedRangeKM = car.ratedRangeKM
			car.active.startNotice.ratedRangeKM = car.ratedRangeKM
		}
		if ending := car.endingTripMetrics(); !retained && ending != nil && car.ratedRangeKM != nil {
			ending.ratedRangeKM = car.ratedRangeKM
		}
	case "odometer":
		car.odometerKM = nonnegativeReading(value)
		if ending := car.endingTripMetrics(); !retained && ending != nil && car.odometerKM != nil {
			ending.odometerKM = car.odometerKM
		}
	case "elevation", "heading":
		n, err := strconv.ParseFloat(value, 64)
		if field == "heading" {
			tele.heading = nil
			if err == nil && n >= 0 && n < 360 {
				tele.heading = &n
			}
		} else {
			tele.elevation = nil
			if err == nil && n >= -500 && n <= 10000 {
				tele.elevation = &n
			}
		}
	case "speed":
		if retained {
			break
		}
		speed := nonnegativeReading(value)
		tele.speed = speed
		if car.active != nil && car.active.live != nil {
			car.active.live.setSpeed(speed)
		}
		if car.active == nil && car.finishing == nil {
			car.lastSpeed, car.lastSpeedAt = speed, now
		} else if car.active != nil && speed != nil &&
			(car.active.metrics.maxSpeed == nil || *speed > *car.active.metrics.maxSpeed) {
			car.active.metrics.maxSpeed = speed
		}
	case activeRouteTopic:
		car.navigation = parseActiveNavigation(value)
		if car.active != nil && car.active.live != nil {
			car.active.live.setNavigation(car.navigation)
		}
		if !retained {
			car.navigationAt = now
			if alert := car.navigationNotice(t.arrivalThreshold, now); alert != nil {
				events = append(events, *alert)
			}
		}
	case "update_available":
		if value != "true" && value != "false" {
			return events
		}
		available := value == "true"
		previous := car.updateAvailable
		car.updateAvailable = &available
		if !retained && previous != nil && !*previous && available {
			add(updateAvailable)
			events[len(events)-1].software = tele.software
		}
	case "locked", "doors_open", "windows_open", "trunk_open", "frunk_open", "is_climate_on", "is_user_present",
		"driver_front_door_open", "driver_rear_door_open", "passenger_front_door_open", "passenger_rear_door_open",
		"driver_front_window_open", "driver_rear_window_open", "passenger_front_window_open", "passenger_rear_window_open":
		car.parking.apply(field, value, car.state, retained, now, t.parkingDelay)
	case "charging_state", "charge_limit_soc", "charge_energy_added", "scheduled_charging_start_time", "plugged_in",
		"charger_power", "time_to_full_charge", "charger_voltage", "charger_actual_current":
		car.charge.apply(field, value, retained, now)
		if t.trackPowerDrop && !car.offline && !retained {
			if alert := car.powerWatch.observe(car, field, now); alert != nil {
				events = append(events, event{kind: chargePowerDrop, carID: carID, carName: car.name, battery: car.battery, powerDrop: alert, occurredAt: now})
			}
		}
	case "geofence":
		previous := car.geofence
		car.geofence = &value
		if !retained && previous != nil && *previous != value {
			alert := geofenceAlert{}
			if t.geofences[*previous] {
				alert.left = *previous
			}
			if t.geofences[value] {
				alert.arrived = value
			}
			if alert.left != "" || alert.arrived != "" {
				events = append(events, event{kind: geofenceChange, carID: carID, carName: car.name, battery: car.battery, fence: &alert})
			}
		}
	default:
		car.tires.apply(field, value, retained, now)
	}
	return events
}

func (car *vehicle) navigationNotice(threshold int, now time.Time) *event {
	nav := car.navigation
	if sameNavigationDestination(car.navigationAlert, nav) {
		return nil
	}
	car.navigationAlert = nil
	if threshold <= 0 || car.state != "driving" || nav == nil || nav.arrival == nil || *nav.arrival > float64(threshold) {
		return nil
	}
	car.navigationAlert = nav
	return &event{kind: navigationLowBattery, carID: car.id, carName: car.name, navigation: nav, occurredAt: now}
}

func (car *vehicle) endingTripMetrics() *tripReadings {
	if car.finishing == nil || car.active != nil || car.state == "charging" {
		return nil
	}
	return &car.finishing.metrics.end
}

func (car *vehicle) tripNotices(now time.Time) (events []event) {
	if car.finishing != nil {
		events = car.finishing.notices(now)
		if car.finishing.endNotice == nil {
			car.finishing = nil
		}
	}
	if car.active != nil {
		if car.active.startNotice != nil {
			car.active.startNotice.navigation = car.navigation
		}
		events = append(events, car.active.notices(now)...)
	}
	return events
}

func (car *vehicle) notices(now time.Time) []event {
	events := car.tripNotices(now)
	if !car.charge.ended.IsZero() && !now.Before(car.charge.ended.Add(vehicleAlertGrace)) {
		events = append(events, *car.charge.endedEvent(car))
	}
	if issues := car.parking.notice(car.state, now); len(issues) > 0 {
		events = append(events, event{kind: parkingSafety, carID: car.id, carName: car.name, parking: issues})
	}
	if alerts := car.tires.notices(now); len(alerts) > 0 {
		events = append(events, event{kind: tirePressure, carID: car.id, carName: car.name, tires: alerts})
	}
	return events
}
