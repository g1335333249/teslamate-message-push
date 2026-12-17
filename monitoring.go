package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"time"

	bolt "go.etcd.io/bbolt"
)

func putExtra(s *usageStore, key string, x any) error {
	raw, err := json.Marshal(x)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(extrasBucket).Put([]byte(key), raw) })
}

func extras[T any](s *usageStore, prefix string) ([]T, error) {
	var list []T
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(extrasBucket).Cursor()
		p := []byte(prefix)
		for k, v := c.Seek(p); bytes.HasPrefix(k, p); k, v = c.Next() {
			var item T
			if err := json.Unmarshal(v, &item); err != nil {
				return err
			}
			list = append(list, item)
		}
		return nil
	})
	return list, err
}

func (c config) notifyOnce(v vehicleSnapshot, key, kind, text string, at time.Time, card *feishuCard) {
	if !c.enabled(kind) {
		return
	}
	if card == nil {
		x := newTeslaMateCard(labelFor(kind), "orange")
		x.Elements = append(x.Elements, cardNote(displayCar(v.id, v.name)+" · "+at.In(c.reportZone).Format("01-02 15:04")), cardElement{Tag: "div", Text: plain(text)})
		card = &x
	}
	err := c.outbox.enqueueUnique(event{kind: kind, carID: v.id, carName: v.name, observedAt: at, zone: c.reportZone, custom: card}, fmt.Sprintf("once/%d/%s/%s", v.id, kind, key))
	if err != nil {
		log.Printf("store %s alert: %v", kind, err)
	}
}

type parkedReading struct {
	at    time.Time
	level int
}

type trendReading struct {
	At          time.Time
	Bars, Raw   [4]float64
	Hours, Loss float64
}

type localWatch struct {
	parkedAt, online, plugged, driving, lastTire, lastSentry, startSentry time.Time
	anchor                                                                *coordinate
	movedAt                                                               time.Time
	drop                                                                  []parkedReading
	sentryBase                                                            int
	sentryFloor                                                           int
}

func (w *localWatch) check(ctx context.Context, db *sql.DB, c config, v vehicleSnapshot, now time.Time) {
	id := v.id
	push := func(kind string, start time.Time, text string) {
		c.notifyOnce(v, fmt.Sprint(start.Unix()), kind, text, now, nil)
	}
	park := parked(v.state) && v.state != "charging" && !v.offline
	if v.state == "driving" {
		if w.driving.IsZero() {
			w.driving = now
		}
		last := laterTime(w.driving, v.telemetry.fixAt)
		if c.on("stalled") && now.Sub(last) >= c.minutes("staleMinutes") {
			push("stalled", last, "行驶中 "+durationLabel(now.Sub(last))+" 未收到新定位，请检查 TeslaMate 采集状态。")
		}
	} else {
		w.driving = time.Time{}
	}
	if !park {
		w.parkedAt = time.Time{}
		w.anchor = nil
		w.drop = nil
		w.movedAt = time.Time{}
	}
	if park && w.parkedAt.IsZero() {
		w.parkedAt = now
	}
	if park && v.state == "online" && v.sentry != nil && !*v.sentry {
		if w.online.IsZero() {
			w.online = now
		}
		if c.on("awake") && now.Sub(w.online) >= c.minutes("awakeMinutes") {
			push("awake", w.online, "停车后已连续在线 "+durationLabel(now.Sub(w.online))+"，哨兵关闭，当前未充电。")
		}
	} else {
		w.online = time.Time{}
	}
	if c.on("moved") && park && v.fix != nil && !v.telemetry.fixAt.IsZero() {
		if w.anchor == nil {
			w.anchor = v.fix
		}
		m := distanceKM(*w.anchor, *v.fix) * 1000
		if m >= c.number("moveMeters") {
			if w.movedAt.IsZero() {
				w.movedAt = v.telemetry.fixAt
			}
			if v.telemetry.fixAt.Sub(w.movedAt) >= 15*time.Second {
				push("moved", w.parkedAt, fmt.Sprintf("停车定位变化约 %.0f 米，未观测到行驶状态。请核实定位是否漂移。", m))
			}
		} else {
			w.movedAt = time.Time{}
		}
	}
	if park && c.on("rapidDrop") && v.battery != nil {
		for len(w.drop) > 0 && now.Sub(w.drop[0].at) > 61*time.Minute {
			w.drop = w.drop[1:]
		}
		if len(w.drop) == 0 || now.Sub(w.drop[len(w.drop)-1].at) >= time.Minute {
			w.drop = append(w.drop, parkedReading{now, *v.battery})
		}
		if now.Sub(w.drop[0].at) >= 59*time.Minute && float64(w.drop[0].level-*v.battery) >= c.number("dropHour") {
			push("rapidDrop", w.parkedAt, fmt.Sprintf("过去一小时停车掉电 %d%%", w.drop[0].level-*v.battery))
		}
	}
	if park && c.on("homePlug") && v.charge.plugged != nil && *v.charge.plugged && v.charge.status != "Complete" && v.charge.schedule.Before(now) && v.charge.target != nil && v.battery != nil && *v.battery < *v.charge.target && v.fence != "" && len(c.homeChargingIDs) > 0 && db != nil {
		if w.plugged.IsZero() {
			w.plugged = now
		}
		if now.Sub(w.plugged) >= c.minutes("plugMinutes") {
			var home bool
			if db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM geofences WHERE id=ANY($1::int[]) AND name=$2)", sqlIDs(c.homeChargingIDs), v.fence).Scan(&home) == nil && home {
				push("homePlug", w.plugged, "家充已插枪 "+durationLabel(now.Sub(w.plugged))+"，低于目标电量且未开始充电。")
				w.plugged = now.Add(24 * time.Hour)
			} else {
				w.plugged = now
			}
		}
	} else {
		w.plugged = time.Time{}
	}
	if c.on("tireTrend") && now.Sub(w.lastTire) >= time.Hour {
		row := trendReading{At: now}
		ok := true
		sum := 0.
		for i, t := range v.tires.wheels {
			if t.pressure == nil || *t.pressure <= 0 {
				ok = false
				break
			}
			row.Bars[i] = *t.pressure
			sum += *t.pressure
		}
		if ok {
			w.lastTire = now
			row.Raw = row.Bars
			for i, val := range row.Bars {
				row.Bars[i] = val - (sum-val)/3
			}
			prefix := fmt.Sprintf("tyres/%d/", id)
			if putExtra(c.store, prefix+now.Format("20060102"), row) == nil {
				history, _ := extras[trendReading](c.store, prefix)
				if len(history) >= 3 {
					a, b := history[len(history)-3], history[len(history)-2]
					if now.Sub(a.At) <= 4*24*time.Hour {
						for i, x := range row.Bars {
							if a.Bars[i] > b.Bars[i] && b.Bars[i] > x && a.Bars[i]-x >= c.number("tireDelta") {
								c.notifyOnce(v, now.Format("20060102")+tireWheels[i].key, "tireTrend", fmt.Sprintf("%s相对其他三轮连续下降 %.2f bar，请核对冷胎读数。", tireWheels[i].name, a.Bars[i]-x), now, nil)
							}
						}
					}
				}
			}
		}
	}
	if c.on("sentryRate") && park && v.sentry != nil && *v.sentry && v.battery != nil {
		if w.lastSentry.IsZero() {
			w.lastSentry = now
			w.startSentry = now
			w.sentryFloor = *v.battery
			w.sentryBase = *v.battery
		}
		w.sentryFloor = min(w.sentryFloor, *v.battery)
		if now.Sub(w.lastSentry) >= time.Hour {
			prefix := fmt.Sprintf("sentry/%d/", id)
			history, _ := extras[trendReading](c.store, prefix)
			hours, loss := 0., 0.
			for _, h := range history {
				if h.At.After(now.AddDate(0, 0, -30)) {
					hours += h.Hours
					loss += h.Loss
				}
			}
			row := trendReading{At: now, Hours: now.Sub(w.lastSentry).Hours(), Loss: float64(w.sentryBase - w.sentryFloor)}
			if hours >= 6 && loss > 0 && row.Loss/row.Hours >= loss/hours*c.number("sentryRatio") {
				push("sentryRate", w.startSentry, fmt.Sprintf("本小时掉电 %.0f%%，近 30 天有效观测平均 %.2f%%/小时。", row.Loss, loss/hours))
			}
			_ = putExtra(c.store, prefix+fmt.Sprint(now.Unix()), row)
			w.lastSentry = now
			w.sentryBase = w.sentryFloor
		}
	} else {
		w.lastSentry = time.Time{}
	}
}

func compareRecent(ctx context.Context, db *sql.DB, c config, v vehicleSnapshot, now time.Time) {
	if c.on("routeSpike") {
		var id int
		var rate, avg float64
		err := db.QueryRowContext(ctx, `WITH recent AS (SELECT * FROM drives WHERE car_id=$1 AND end_date BETWEEN $2::timestamp-interval '10 minutes' AND $2 ORDER BY end_date DESC LIMIT 1)
 SELECT r.id,(r.start_rated_range_km-r.end_rated_range_km)/r.distance,
 sum(d.start_rated_range_km-d.end_rated_range_km)/sum(d.distance)
 FROM recent r JOIN drives d ON d.car_id=r.car_id AND d.end_date<r.start_date AND d.start_date>=r.start_date-interval '90 days'
 AND coalesce(d.start_geofence_id,-d.start_address_id)=coalesce(r.start_geofence_id,-r.start_address_id)
 AND coalesce(d.end_geofence_id,-d.end_address_id)=coalesce(r.end_geofence_id,-r.end_address_id)
 WHERE d.distance>=3 AND r.distance>=3 AND d.start_rated_range_km>d.end_rated_range_km
 GROUP BY r.id,r.distance,r.start_rated_range_km,r.end_rated_range_km HAVING count(*)>=3`, v.id, now.UTC()).Scan(&id, &rate, &avg)
		if err == nil && avg > 0 && rate >= avg*c.number("energyRatio") {
			c.notifyOnce(v, fmt.Sprint(id), "routeSpike", fmt.Sprintf("本次每公里表显消耗较同向路线近 90 天均值高 %.0f%%。", 100*(rate/avg-1)), now, nil)
		}
	}
	if c.on("lossSpike") {
		var id int
		var rate, avg float64
		err := db.QueryRowContext(ctx, `WITH costs AS (SELECT id,end_date,geofence_id,100*(1-charge_energy_added::float/charge_energy_used) loss FROM charging_processes WHERE car_id=$1 AND end_date BETWEEN $2::timestamp-interval '90 days' AND $2 AND charge_energy_added>=5 AND charge_energy_used>=charge_energy_added),
 latest AS (SELECT * FROM costs ORDER BY end_date DESC LIMIT 1)
 SELECT l.id,l.loss,avg(c.loss) FROM latest l JOIN costs c ON c.end_date<l.end_date AND c.geofence_id IS NOT DISTINCT FROM l.geofence_id WHERE l.end_date>$2::timestamp-interval '10 minutes' GROUP BY l.id,l.loss HAVING count(*)>=3`, v.id, now.UTC()).Scan(&id, &rate, &avg)
		if err == nil && rate-avg >= c.number("lossDelta") {
			c.notifyOnce(v, fmt.Sprint(id), "lossSpike", fmt.Sprintf("充电损耗 %.1f%%，同围栏分类历史均值 %.1f%%。", rate, avg), now, nil)
		}
	}
}

func runAnalysis(ctx context.Context, base config, db *sql.DB, snapshots func() ([]vehicleSnapshot, bool), cycles <-chan vehicleSnapshot) {
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	watches := map[int]*localWatch{}
	var last time.Time
	var lastDue string
	for {
		select {
		case <-ctx.Done():
			return
		case v := <-cycles:
			c := base.current()
			if db == nil || !c.on("cycle") {
				continue
			}
			now := time.Now().In(c.reportZone)
			query, cancel := context.WithTimeout(ctx, 12*time.Second)
			card, prev, e := cycleReport(query, db, c, v, now)
			cancel()
			if e == nil {
				c.notifyOnce(v, fmt.Sprint(prev), "cycle", "", now, &card)
			} else if e != sql.ErrNoRows {
				log.Printf("cycle analysis: %v", e)
			}
		case <-timer.C:
			c := base.current()
			now := time.Now().In(c.reportZone)
			if c.on("recurring") && c.on("ledger") && lastDue != now.Format(time.DateOnly) {
				rules, err := extras[expense](c.store, "rule/")
				if err == nil {
					lastDue = now.Format(time.DateOnly)
					for _, rule := range rules {
						if len(c.carIDs) == 0 || c.carIDs[rule.Car] {
							if err := postDue(c, rule.Car, midnight(now)); err != nil {
								log.Printf("recurring: %v", err)
								lastDue = ""
							}
						}
					}
				}
			}
			cars, connected := snapshots()
			if !connected {
				clear(watches)
				continue
			}
			slow := now.Sub(last) >= time.Minute
			if slow {
				last = now
			}
			for _, v := range cars {
				if watches[v.id] == nil {
					watches[v.id] = &localWatch{}
				}
				query, cancel := context.WithTimeout(ctx, 4*time.Second)
				watches[v.id].check(query, db, c, v, now)
				if slow && db != nil {
					compareRecent(query, db, c, v, now)
				}
				cancel()
			}
		}
	}
}
