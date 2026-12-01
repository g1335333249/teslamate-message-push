package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	driveStart      = "drive_start"
	driveEnd        = "drive_end"
	chargeStart     = "charge_start"
	chargeEnd       = "charge_end"
	lowBattery      = "low_battery"
	updateAvailable = "update_available"
	sentryEnergy    = "sentry_energy"
)

var eventTitles = map[string]string{
	driveStart: "行程开始", driveEnd: "行程结束",
	chargeStart: "开始充电", chargeEnd: "充电结束",
	lowBattery: "低电量提醒", updateAvailable: "有软件更新可用",
	sentryEnergy: "哨兵耗电提醒",
}

var vehicleTopics = []string{"display_name", "state", "battery_level", "update_available"}
var tripTopics = []string{"location", "power"}

type event struct {
	kind    string
	carID   int
	carName string
	battery *int
	route   *tripMap
	sentry  *sentryAlert
}

func (e event) text() string {
	name := e.carName
	if name == "" {
		name = fmt.Sprintf("车辆 #%d", e.carID)
	}
	message := fmt.Sprintf("TeslaMate · %s\n车辆：%s", eventTitles[e.kind], name)
	if e.battery != nil {
		message += fmt.Sprintf("\n最近一次上报电量：%d%%", *e.battery)
	}
	if e.sentry != nil {
		message += "\n" + e.sentry.text()
	}
	return message
}

type vehicle struct {
	name            string
	state           string
	battery         *int
	updateAvailable *bool
	lastFix         *coordinate
	lastPower       string
	lastPowerAt     time.Time
	active          *trip
	finishing       *trip
}

type tracker struct {
	cars       map[int]*vehicle
	threshold  int
	trackTrips bool
	powerScale float64
}

// Retained messages establish the current baseline on initial subscription and reconnect.
func (t *tracker) apply(carID int, field, value string, retained bool, now time.Time) []event {
	car := t.cars[carID]
	if car == nil {
		car = &vehicle{}
		t.cars[carID] = car
	}

	events := car.notices(now)
	add := func(kind string) {
		events = append(events, event{kind: kind, carID: carID, carName: car.name, battery: car.battery})
	}
	value = strings.TrimSpace(value)
	switch field {
	case "display_name":
		car.name = strings.Join(strings.Fields(value), " ")
	case "location":
		if point, ok := parseLocation(value); ok {
			car.lastFix = &point
			if !retained && car.active != nil {
				car.active.location(point, now)
			}
			if !retained && car.finishing != nil && car.active == nil {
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
		// TeslaMate also reports offline during a temporary loss of contact mid-drive.
		if value == "offline" && (previous == "driving" || previous == "charging") {
			if car.active != nil {
				car.active.breakTrace()
			}
			return events
		}
		car.state = value
		if t.trackTrips && value == "driving" && car.active == nil {
			car.active = &trip{started: now, partial: retained || previous == ""}
			if !car.active.partial && car.lastFix != nil {
				car.active.location(*car.lastFix, now)
			}
			if !car.active.partial && now.Sub(car.lastPowerAt) <= driveGrace {
				car.active.power(car.lastPower, t.powerScale, now)
			}
		}
		if retained && value != "driving" {
			car.active = nil
		}
		if retained || previous == "" || previous == value {
			return events
		}
		switch previous {
		case "driving":
			if car.active == nil {
				add(driveEnd)
			} else {
				if car.finishing != nil {
					events = append(events, car.finishing.notices(now.Add(driveGrace))...)
				}
				car.active.finish(event{kind: driveEnd, carID: carID, carName: car.name, battery: car.battery}, now)
				car.finishing, car.active = car.active, nil
			}
		case "charging":
			add(chargeEnd)
		}
		switch value {
		case "driving":
			if car.active == nil {
				add(driveStart)
			} else {
				car.active.startNotice = &event{kind: driveStart, carID: carID, carName: car.name, battery: car.battery}
			}
		case "charging":
			add(chargeStart)
		}
	case "battery_level":
		level, err := strconv.Atoi(value)
		if err != nil || level < 0 || level > 100 {
			return events
		}
		previous := car.battery
		car.battery = &level
		if !retained && previous != nil && *previous > t.threshold && level <= t.threshold {
			add(lowBattery)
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
		}
	}
	return events
}

func (car *vehicle) notices(now time.Time) (events []event) {
	if car.finishing != nil {
		events = car.finishing.notices(now)
		if car.finishing.endNotice == nil {
			car.finishing = nil
		}
	}
	if car.active != nil {
		events = append(events, car.active.notices(now)...)
	}
	return events
}
