package main

import (
	"strconv"
	"strings"
	"time"
)

const sentryGrace = 2 * time.Second

type sentryDrop struct {
	at, ready time.Time
	level     int
	rangeKM   *float64
	confirmed bool
}

type sentryWatch struct {
	standby                       bool
	minAge                        time.Duration
	mode                          bool
	modeKnown                     bool
	parked                        bool
	battery                       *int
	ratedRangeKM                  *float64
	armedAt                       time.Time
	floor, notifiedAt, baseline   int
	floorRangeKM, notifiedRangeKM *float64
	hasBaseline                   bool
	startedAt                     time.Time
	alerted                       bool
	pending                       *sentryDrop
}

// Retained observations can establish a baseline but cannot report a drop.
func (w *sentryWatch) apply(field, value string, retained bool, now time.Time) {
	wasTracking := w.tracking()
	switch field {
	case "state":
		w.parked = value == "online" || (w.standby && (value == "asleep" || value == "suspended"))
	case "sentry_mode":
		switch strings.ToLower(value) {
		case "true", "sentrymodearmed", "sentrymodeaware", "sentrymodetriggered":
			w.mode, w.modeKnown = true, true
		case "false", "sentrymodeoff", "sentrymodeidle":
			w.mode, w.modeKnown = false, true
		case "":
			// Sleeping vehicles can omit the mode. Only an explicit off reading starts standby tracking.
			if !w.standby {
				w.modeKnown = false
			}
		default:
			return
		}
	case "battery_level":
		level, err := strconv.Atoi(value)
		if err != nil || level < 0 || level > 100 {
			return
		}
		w.battery = &level
	case ratedRangeTopic:
		w.ratedRangeKM = nonnegativeReading(value)
	default:
		return
	}
	if !w.tracking() {
		w.hasBaseline, w.pending = false, nil
		return
	}
	if !wasTracking {
		w.armedAt = now.Add(sentryGrace)
		w.startedAt, w.alerted = time.Time{}, false
	}
	if retained || !w.hasBaseline || now.Before(w.armedAt) {
		if w.battery != nil {
			if !w.hasBaseline {
				w.startedAt = now
			}
			w.baseline = *w.battery
			w.floor, w.notifiedAt, w.hasBaseline = *w.battery, *w.battery, true
			w.floorRangeKM, w.notifiedRangeKM = w.ratedRangeKM, w.ratedRangeKM
		}
		w.pending = nil
		return
	}
	if field != "battery_level" {
		return
	}

	level := *w.battery
	if level >= w.floor {
		w.pending = nil
		return
	}
	if w.pending == nil || w.pending.level != level {
		w.pending = &sentryDrop{at: now, ready: now.Add(sentryGrace), level: level}
	}
}

func (w *sentryWatch) tracking() bool {
	return w.modeKnown && w.parked && w.mode != w.standby
}

func (w *sentryWatch) commit(now time.Time, store *usageStore, carID, threshold int) (*sentryAlert, error) {
	if w.pending != nil && !now.Before(w.pending.ready) {
		drop := w.pending
		if !drop.confirmed {
			drop.rangeKM, drop.confirmed = w.ratedRangeKM, true
		}
		points := w.floor - drop.level
		var rangeDelta *float64
		if w.floorRangeKM != nil && drop.rangeKM != nil {
			km := *drop.rangeKM - *w.floorRangeKM
			rangeDelta = &km
		}
		if err := store.recordParkingDrain(drop.at, carID, points, w.standby, rangeDelta); err != nil {
			w.pending.ready = now.Add(10 * time.Second)
			return nil, err
		}
		w.floor, w.floorRangeKM, w.pending = drop.level, drop.rangeKM, nil
	}
	if !w.hasBaseline || w.notifiedAt-w.floor < threshold || w.alerted || now.Sub(w.startedAt) < w.minAge {
		return nil, nil
	}
	alert := &sentryAlert{
		total: w.baseline - w.floor, from: w.notifiedAt, to: w.floor, duration: now.Sub(w.startedAt),
		fromRangeKM: w.notifiedRangeKM, toRangeKM: w.floorRangeKM,
	}
	w.notifiedAt, w.notifiedRangeKM, w.alerted = w.floor, w.floorRangeKM, w.standby
	return alert, nil
}

type sentryAlert struct {
	from, to, total        int
	fromRangeKM, toRangeKM *float64
	capacity               float64
	duration               time.Duration
}
