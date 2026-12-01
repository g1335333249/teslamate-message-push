package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const sentryGrace = 2 * time.Second

type sentryDrop struct {
	at, ready time.Time
	level     int
}

type sentryWatch struct {
	mode              bool
	parked            bool
	battery           *int
	armedAt           time.Time
	floor, notifiedAt int
	hasBaseline       bool
	pending           *sentryDrop
}

// Retained observations can establish a baseline but cannot report a drop.
func (w *sentryWatch) apply(field, value string, retained bool, now time.Time) {
	wasParkedSentry := w.mode && w.parked
	switch field {
	case "state":
		w.parked = value == "online"
	case "sentry_mode":
		switch strings.ToLower(value) {
		case "true", "sentrymodearmed", "sentrymodeaware", "sentrymodetriggered":
			w.mode = true
		case "false", "", "sentrymodeoff", "sentrymodeidle":
			w.mode = false
		default:
			return
		}
	case "battery_level":
		level, err := strconv.Atoi(value)
		if err != nil || level < 0 || level > 100 {
			return
		}
		w.battery = &level
	default:
		return
	}
	if !w.mode || !w.parked {
		w.hasBaseline, w.pending = false, nil
		return
	}
	if !wasParkedSentry {
		w.armedAt = now.Add(sentryGrace)
	}
	if retained || !w.hasBaseline || now.Before(w.armedAt) {
		if w.battery != nil {
			w.floor, w.notifiedAt, w.hasBaseline = *w.battery, *w.battery, true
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

func (w *sentryWatch) commit(now time.Time, store *usageStore, carID, threshold int) (*sentryAlert, error) {
	if w.pending == nil || now.Before(w.pending.ready) {
		return nil, nil
	}
	drop := *w.pending
	points := w.floor - drop.level
	if err := store.recordSentry(drop.at, carID, points); err != nil {
		w.pending.ready = now.Add(10 * time.Second)
		return nil, err
	}
	w.floor, w.pending = drop.level, nil
	if w.notifiedAt-drop.level < threshold {
		return nil, nil
	}
	alert := &sentryAlert{from: w.notifiedAt, to: drop.level}
	w.notifiedAt = drop.level
	return alert, nil
}

type sentryAlert struct {
	from, to int
	capacity float64
}

func (a sentryAlert) text() string {
	points := a.from - a.to
	line := fmt.Sprintf("停车且开启哨兵期间，电量从 %d%% 降到 %d%%，下降 %d 个百分点。", a.from, a.to, points)
	if a.capacity > 0 {
		line += fmt.Sprintf("\n按可用电池容量折算约 %.2f kWh。", a.capacity*float64(points)/100)
	}
	return line + "\n掉电可能包含其他停车用电。"
}
