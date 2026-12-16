package main

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

var parkingBucket = []byte("parking_sessions_v1")

type parkingSession struct {
	Start, ModeAt time.Time
	Sentry        time.Duration
	On            bool
	Battery       *int
	Range         *float64
	Place         string
	Incomplete    bool
}
type parkingCheckpoint struct {
	Session                   parkingSession
	At, Start                 time.Time
	Standby, Alerted          bool
	Floor, Notified, Baseline int
	NotifiedRange             *float64
}

func (w *drainWatches) active() *sentryWatch {
	for _, v := range []*sentryWatch{&w.sentry, &w.standby} {
		if v.tracking() && v.hasBaseline {
			return v
		}
	}
	return nil
}
func (w *drainWatches) checkpoint(store *usageStore, id int, now time.Time, force bool) {
	if !w.restored || !force && now.Sub(w.saved) < time.Minute {
		return
	}
	key := []byte(strconv.Itoa(id))
	state := parkingCheckpoint{At: now, Session: w.session}
	if state.Session.On && !state.Session.ModeAt.IsZero() {
		state.Session.Sentry += now.Sub(state.Session.ModeAt)
		state.Session.ModeAt = now
	}
	if v := w.active(); v != nil {
		state.Start, state.Standby, state.Alerted = v.startedAt, v.standby, v.alerted
		state.Floor, state.Notified, state.Baseline, state.NotifiedRange = v.floor, v.notifiedAt, v.baseline, v.notifiedRangeKM
	}
	data, err := json.Marshal(state)
	if err == nil {
		err = store.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(parkingBucket)
			if state.Start.IsZero() && state.Session.Start.IsZero() {
				return b.Delete(key)
			}
			return b.Put(key, data)
		})
	}
	if err != nil {
		log.Printf("save parking state: %v", err)
	} else {
		w.saved = now
	}
}
func (w *drainWatches) resume(store *usageStore, car *vehicle, now time.Time) {
	if w.restored {
		return
	}
	if car.state == "" {
		return
	}
	if !parked(car.state) || car.state == "charging" {
		w.restored = true
		w.checkpoint(store, car.id, now, true)
		return
	}
	v := w.active()
	if v == nil || now.Before(v.armedAt) {
		return
	}
	var saved parkingCheckpoint
	err := store.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(parkingBucket).Get([]byte(strconv.Itoa(car.id)))
		if raw == nil {
			return nil
		}
		return json.Unmarshal(raw, &saved)
	})
	w.restored = true
	if err != nil {
		log.Printf("load parking state: %v", err)
	}
	// Do not infer energy loss from the difference across a disconnect.
	if err == nil && !saved.Start.IsZero() && saved.Standby == v.standby && now.Sub(saved.At) >= 0 && now.Sub(saved.At) <= 30*time.Minute && saved.Floor == v.floor {
		v.baseline, v.notifiedAt, v.notifiedRangeKM, v.alerted = saved.Baseline, saved.Notified, saved.NotifiedRange, saved.Alerted
		v.startedAt = saved.Start.Add(now.Sub(saved.At))
		w.session = saved.Session
		if !w.session.Start.IsZero() {
			w.session.Incomplete = true
			w.session.ModeAt = now
		}
	}
	w.checkpoint(store, car.id, now, true)
}
func (car *vehicle) readyChargeStart(now time.Time) *event {
	e := car.startingCharge
	if e == nil || now.Before(e.occurredAt.Add(vehicleAlertGrace)) && car.state == "charging" && !car.offline {
		return nil
	}
	car.startingCharge = nil
	if car.state == "charging" && !car.offline {
		current := car.charge
		e.progress = &current
		e.battery, e.ratedRangeKM = car.battery, car.ratedRangeKM
	}
	return e
}

func (w *drainWatches) observeParking(c *vehicle, field string, retained bool, cfg config, now time.Time) *event {
	p := &w.session
	if c.state == "driving" || c.state == "charging" {
		old := *p
		if field == "state" && !retained {
			saveParking(cfg, c.id, old, c.battery, now)
		}
		*p = parkingSession{}
		if !retained && field == "state" && c.state == "driving" && !old.Start.IsZero() && cfg.parkingMinimum > 0 && now.Sub(old.Start) >= cfg.parkingMinimum {
			card := newTeslaMateCard(eventTitles[parkingSummary], "turquoise")
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(c.id, c.name))})
			old.append(&card, c.snapshot(nil), cfg, now)
			return &event{kind: parkingSummary, locationHidden: cfg.on("privacy"), carID: c.id, carName: c.name, custom: &card}
		}
		return nil
	}
	if !parked(c.state) || c.offline {
		if !p.Start.IsZero() {
			p.Incomplete = true
		}
		return nil
	}
	if p.Start.IsZero() {
		*p = parkingSession{Start: now, ModeAt: now, Incomplete: retained}
	}
	if p.Battery == nil {
		p.Battery = c.battery
	}
	if p.Range == nil {
		p.Range = c.ratedRangeKM
	}
	if (p.Place == "" || field == "geofence" && !retained) && c.geofence != nil && *c.geofence != "" {
		p.Place = *c.geofence
	}
	if w.sentry.modeKnown && w.sentry.mode != p.On {
		if p.On {
			p.Sentry += now.Sub(p.ModeAt)
		}
		p.ModeAt = now
		p.On = w.sentry.mode
	}
	return nil
}
func (p parkingSession) append(card *feishuCard, c vehicleSnapshot, cfg config, now time.Time) {
	if p.Start.IsZero() {
		card.Elements = append(card.Elements, cardNote("当前没有停车观测记录。"))
		return
	}
	d := now.Sub(p.Start)
	on := p.Sentry
	if p.On {
		on += now.Sub(p.ModeAt)
	}
	place := p.Place
	if place == "" {
		place = c.fence
	}
	if cfg.on("privacy") {
		place = ""
	}
	card.Elements = append(card.Elements, cardNote(place+"　"+cardPeriod(p.Start, now, cfg.reportZone)))
	value, detail := batteryChange(p.Battery, c.battery)
	km, change := ratedRangeChange(p.Range, c.ratedRangeKM)
	card.Elements = append(card.Elements, metricRow(metricColumn("停车观测", durationLabel(d), ""), metricColumn("哨兵开启", formatDurationMinutes(int(on.Round(time.Minute)/time.Minute)), "")), metricRow(metricColumn("电量变化", value, detail), metricColumn("表显续航", km, change)))
	if cfg.store != nil {
		var parts []string
		for _, s := range []struct {
			label  string
			bucket []byte
		}{{"哨兵开启", sentryBucket}, {"哨兵关闭", standbyBucket}} {
			totals, err := cfg.store.parkingDrainTotals(p.Start, now, map[int]bool{c.id: true}, s.bucket)
			if err == nil {
				parts = append(parts, fmt.Sprintf("%s期间掉电 %d%%", s.label, totals[c.id].points))
			}
		}
		if len(parts) > 0 {
			card.Elements = append(card.Elements, cardNote(strings.Join(parts, " · ")))
		}
	}
	cap := cfg.sentryCapacity[c.id]
	if cap == 0 {
		cap = cfg.newCapacity[c.id]
	}
	if cap > 0 && p.Battery != nil && c.battery != nil && *p.Battery > *c.battery {
		kwh := cap * float64(*p.Battery-*c.battery) / 100
		line := fmt.Sprintf("估算耗电 %.2f kWh", kwh)
		if cfg.prices.electric > 0 {
			line += fmt.Sprintf(" · 电费约 %.2f", cfg.prices.electric*kwh)
		}
		card.Elements = append(card.Elements, cardNote(line))
	}
	if p.Incomplete {
		card.Elements = append(card.Elements, cardNote("仅统计已观测时段。掉电按已确认记录分类，可能与起止差值不同。"))
	}
}
