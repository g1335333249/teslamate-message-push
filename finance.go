package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type adjustments struct {
	Service, Parking, Discount float64
	Basis                      string
	Rate                       string
}
type expense struct {
	Trip                    int          `json:",omitempty"`
	Extras                  *adjustments `json:",omitempty"`
	Interval                int          `json:",omitempty"`
	Items                   []expense    `json:",omitempty"`
	ID, Day, Category, Note string
	Car, Session            int
	Amount                  float64
}

type station struct {
	Key, Name       string
	Count           int
	KWh, Cost, Peak float64
	Priced          int
	Star            bool
}

type bill struct {
	EndAt                   int64
	Extras                  *adjustments
	Estimate                *float64
	Minutes                 float64
	Key                     string
	ID                      int
	Date, Station           string
	Added, Used, Cost, Peak *float64
	Manual                  bool
	Home                    bool
}

type finance struct {
	Rules                                                                         []expense
	Fuel                                                                          *float64
	Monthly                                                                       map[string]float64
	Expenses                                                                      []expense
	Bills                                                                         []bill
	Stations                                                                      []station
	Categories                                                                    map[string]float64
	KM, Electric, Other, Added, Total, YearTotal, Budget, YearKM, AllTotal, AllKM float64
	Missing, Unpriced                                                             int
	Summary                                                                       []string
}

func carPrefix(kind string, id int) string { return fmt.Sprintf("%s/%d/", kind, id) }

func removeExtra(s *usageStore, key string) error {
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(extrasBucket).Delete([]byte(key)) })
}

func editExpense(ctx context.Context, db *sql.DB, c config, id int, r *http.Request) error {
	var e expense
	if json.NewDecoder(http.MaxBytesReader(nil, r.Body, 32768)).Decode(&e) != nil || len(e.Note) > 300 || len(e.ID) > 120 || strings.Contains(e.ID, "/") {
		return fmt.Errorf("记录格式错误")
	}
	if e.Category == "批量" {
		return batchCharges(ctx, db, c, id, e.Items)
	}
	e.Items = nil
	if e.Extras != nil && (e.Category != "充电" || !e.Extras.valid()) {
		return fmt.Errorf("费用明细无效")
	}
	e.Car = id
	prefix := carPrefix("expense", id)
	if e.Category == "收藏" || e.Category == "取消收藏" {
		if !c.on("stations") || !showChargePlace(c) || e.ID == "" {
			return fmt.Errorf("收藏不可用")
		}
		k := carPrefix("star", id) + e.ID
		if e.Category == "取消收藏" {
			return removeExtra(c.store, k)
		}
		return putExtra(c.store, k, e.ID)
	}
	if !c.on("ledger") {
		return fmt.Errorf("账本未开启")
	}
	if e.Category == "停止周期" && e.ID != "" {
		return removeExtra(c.store, carPrefix("rule", id)+e.ID)
	}
	if e.Category == "删除" && e.ID != "" {
		return removeExtra(c.store, prefix+e.ID)
	}
	if !(e.Amount >= 0 && e.Amount < 1e9) {
		return fmt.Errorf("金额无效")
	}
	e.Amount = math.Round(e.Amount*100) / 100
	day, err := time.ParseInLocation(time.DateOnly, e.Day, c.reportZone)
	if err != nil {
		return fmt.Errorf("日期无效")
	}
	if e.Trip != 0 {
		var ok bool
		if e.Trip < 0 || e.Interval != 0 || e.Category == "充电" || e.Category == "预算" || db == nil || db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM drives WHERE car_id=$1 AND id=$2 AND end_date IS NOT NULL)", id, e.Trip).Scan(&ok) != nil || !ok {
			return fmt.Errorf("关联行程无效")
		}
	}
	e.ID = rand.Text()
	switch e.Category {
	case "预算":
		e.ID = fmt.Sprintf("budget-%d", day.Year())
		e.Session = 0
	case "充电":
		var end time.Time
		if db == nil || db.QueryRowContext(ctx, "SELECT end_date FROM charging_processes WHERE id=$1 AND car_id=$2 AND cost IS NULL AND end_date IS NOT NULL", e.Session, id).Scan(&end) != nil {
			return fmt.Errorf("只能补录本车未记账的已结束充电")
		}
		e.ID = fmt.Sprintf("charge-%d", e.Session)
		e.Day = end.In(c.reportZone).Format(time.DateOnly)
	case "保险", "停车", "洗车", "高速", "保养", "车贷", "其他":
		if e.Interval != 0 {
			if !c.on("recurring") || (e.Interval != 1 && e.Interval != 12) || e.Amount <= 0 || day.Before(midnight(time.Now().In(c.reportZone))) {
				return fmt.Errorf("周期费用需从今天或以后开始")
			}
			e.Session = day.Day()
			return putExtra(c.store, carPrefix("rule", id)+e.ID, e)
		}
		e.Session = 0
	default:
		return fmt.Errorf("费用类别无效")
	}
	return putExtra(c.store, prefix+e.ID, e)
}

func getFinance(ctx context.Context, db *sql.DB, c config, id int, w reportWindow) (finance, error) {
	defer timedQuery(time.Now())
	f := finance{Categories: map[string]float64{}, Monthly: map[string]float64{}}
	if c.on("ledger") && c.on("recurring") {
		if err := postDue(c, id, midnight(time.Now().In(c.reportZone))); err != nil {
			return f, err
		}
		f.Rules, _ = extras[expense](c.store, carPrefix("rule", id))
	}
	all, err := extras[expense](c.store, carPrefix("expense", id))
	if err != nil {
		return f, err
	}
	manual := map[int]expense{}
	year := w.end.Add(-time.Nanosecond).Year()
	if c.on("ledger") {
		for _, e := range all {
			d, _ := time.ParseInLocation(time.DateOnly, e.Day, c.reportZone)
			if e.Category == "预算" {
				if d.Year() == year {
					f.Budget = e.Amount
				}
				continue
			}
			if e.Session != 0 {
				manual[e.Session] = e
				continue
			}
			if !d.Before(w.start) && d.Before(w.end) {
				f.Expenses = append(f.Expenses, e)
				f.Other += e.Amount
				f.Monthly[e.Day[:7]] += e.Amount
				f.Categories[e.Category] += e.Amount
			}
			if d.Year() == year {
				f.YearTotal += e.Amount
			}
			f.AllTotal += e.Amount
		}
	}
	if db == nil {
		f.Total = f.Other
		return f, nil
	}
	y := time.Date(year, 1, 1, 0, 0, 0, 0, c.reportZone)
	err = db.QueryRowContext(ctx, `SELECT coalesce(sum(distance) filter(where end_date >= $2 and end_date<$3),0),
 coalesce(sum(distance) filter(where end_date>=$4 and end_date<$5),0),coalesce(sum(distance),0) FROM drives WHERE car_id=$1 and end_date IS NOT NULL and distance>0`, id, w.start.UTC(), w.end.UTC(), y.UTC(), y.AddDate(1, 0, 0).UTC()).Scan(&f.KM, &f.YearKM, &f.AllKM)
	if err != nil {
		return f, err
	}
	rows, err := db.QueryContext(ctx, `SELECT cp.id,cp.end_date,extract(epoch from cp.end_date-cp.start_date)/60,cp.geofence_id,cp.address_id,cp.charge_energy_added,cp.charge_energy_used,cp.cost,
 CASE WHEN cp.end_date>=$2 AND cp.end_date<$3 THEN (SELECT max(charger_power) FROM charges WHERE charging_process_id=cp.id) END
 FROM charging_processes cp WHERE car_id=$1 AND end_date>start_date ORDER BY end_date DESC`, id, w.start.UTC(), w.end.UTC())
	if err != nil {
		return f, err
	}
	defer rows.Close()
	var places []historicalDrive
	for rows.Next() {
		var b bill
		var p historicalDrive
		var end time.Time
		if err = rows.Scan(&b.ID, &end, &b.Minutes, &p.startGeofence, &p.startAddress, &b.Added, &b.Used, &b.Cost, &b.Peak); err != nil {
			return f, err
		}
		b.Home = p.startGeofence.Valid && c.homeChargingIDs[int(p.startGeofence.Int64)]
		p.id, p.carID = b.ID, id
		b.EndAt = end.Unix()
		b.Date = end.In(c.reportZone).Format("2006-01-02 15:04")
		if e, ok := manual[b.ID]; ok && b.Cost == nil {
			b.Cost = &e.Amount
			b.Manual = true
			b.Extras = e.Extras
		}
		if b.Cost != nil {
			f.AllTotal += *b.Cost
			if end.In(c.reportZone).Year() == year {
				f.YearTotal += *b.Cost
			}
		} else {
			f.Unpriced++
		}
		if end.Before(w.start) || !end.Before(w.end) {
			continue
		}
		if b.Cost != nil {
			f.Electric += *b.Cost
			f.Monthly[b.Date[:7]] += *b.Cost
		} else {
			f.Missing++
		}
		if b.Added != nil {
			f.Added += *b.Added
		}
		places = append(places, p)
		f.Bills = append(f.Bills, b)
	}
	if err = rows.Err(); err != nil {
		return f, err
	}
	if c.on("ledger") && c.on("tariff") && f.Missing > 0 && len(c.tariff) > 0 {
		cc := c
		cc.carIDs = map[int]bool{id: true}
		amounts := map[int]float64{}
		if _, e := homeCosts(ctx, db, cc, reportWindow{start: w.start.Add(-time.Second), end: w.end}, amounts); e == nil {
			for i, b := range f.Bills {
				if amount, ok := amounts[b.ID]; ok && b.Cost == nil {
					f.Bills[i].Estimate = &amount
				}
			}
		}
	}
	chargeNames(ctx, db, c, places)
	stars, _ := extras[string](c.store, carPrefix("star", id))
	buckets := map[string]*station{}
	var homeKWh, homeCost, otherKWh, otherCost float64
	for i, p := range places {
		b := &f.Bills[i]
		var key string
		if showChargePlace(c.current()) {
			b.Station = p.origin
			key = stationKey(p)
		} else {
			b.Station = "地点已隐藏"
		}
		if b.Station == "" {
			b.Station = "未标记地点"
		}
		if b.Cost != nil && b.Added != nil && *b.Added > 0 {
			if b.Home {
				homeKWh += *b.Added
				homeCost += *b.Cost
			} else {
				otherKWh += *b.Added
				otherCost += *b.Cost
			}
		}
		if key == "" || !c.on("stations") || c.on("privacy") {
			continue
		}
		b.Key = key
		if buckets[key] == nil {
			buckets[key] = &station{Key: key, Name: b.Station}
		}
		s := buckets[key]
		s.Count++
		if b.Cost != nil {
			s.Cost += *b.Cost
			s.Priced++
		}
		if b.Added != nil {
			s.KWh += *b.Added
		}
		if b.Peak != nil {
			s.Peak = max(s.Peak, *b.Peak)
		}
	}
	for _, key := range stars {
		if s := buckets[key]; s != nil {
			s.Star = true
		}
	}
	for _, s := range buckets {
		f.Stations = append(f.Stations, *s)
	}
	sort.Slice(f.Stations, func(i, j int) bool {
		a, b := f.Stations[i], f.Stations[j]
		if a.Star != b.Star {
			return a.Star
		}
		if a.Count == b.Count {
			return a.Key < b.Key
		}
		return a.Count > b.Count
	})
	f.Total = f.Electric + f.Other
	f.Categories["充电"] = f.Electric
	if c.prices.fuel > 0 && c.prices.liters > 0 && f.Missing == 0 && f.KM > 0 {
		v := f.KM*c.prices.fuel*c.prices.liters/100 - f.Electric
		f.Fuel = &v
	}
	if c.on("totalCost") {
		if f.KM > 0 {
			f.Summary = append(f.Summary, fmt.Sprintf("百公里已记充电费 %.2f 元 · 综合支出 %.2f 元/百公里", 100*f.Electric/f.KM, 100*f.Total/f.KM))
		}
		if f.AllKM > 0 {
			f.Summary = append(f.Summary, fmt.Sprintf("累计 %.2f 元 · %.3f 元/km · %d 次充电缺费用", f.AllTotal, f.AllTotal/f.AllKM, f.Unpriced))
		}
	} else {
		f.AllTotal = 0
		f.AllKM = 0
		f.Unpriced = 0
	}
	if c.on("savings") && homeKWh > 0 && otherKWh > 0 {
		f.Summary = append(f.Summary, fmt.Sprintf("按本期外充均价 %.2f 元/kWh，已记账家充节省约 %.2f 元", otherCost/otherKWh, otherCost*homeKWh/otherKWh-homeCost))
	}
	return f, nil
}

func chargeAdvice(ctx context.Context, db *sql.DB, c config, v vehicleSnapshot, now time.Time) []string {
	var lines []string
	if c.on("bestTime") && len(c.tariff) > 0 {
		low := c.tariff[0]
		for _, band := range c.tariff {
			if band.rate < low.rate {
				low = band
			}
		}
		end := 1440
		for _, b := range c.tariff {
			if b.minute > low.minute {
				end = b.minute
				break
			}
		}
		lines = append(lines, fmt.Sprintf("家充最低价时段 %02d:%02d–%02d:%02d · %.3f 元/kWh", low.minute/60, low.minute%60, end/60, end%60, low.rate))
	}
	if c.on("chargeETA") && db != nil && v.state == "charging" && v.battery != nil && v.charge.target != nil && *v.battery < *v.charge.target {
		var seconds float64
		var count int
		err := db.QueryRowContext(ctx, `WITH durations AS (SELECT extract(epoch FROM min(ch.date) FILTER (WHERE battery_level>=$3)-min(ch.date) FILTER (WHERE battery_level>=$2)) AS elapsed
 FROM charges ch JOIN charging_processes cp ON ch.charging_process_id=cp.id WHERE cp.car_id=$1 AND cp.end_date>$4 AND cp.start_battery_level<=$2 AND cp.end_battery_level>=$3 GROUP BY cp.id ORDER BY cp.id DESC LIMIT 20)
 SELECT coalesce(percentile_cont(.5) within group(order by elapsed),0),count(*) FROM durations WHERE elapsed>0`, v.id, *v.battery, *v.charge.target, now.AddDate(0, 0, -180).UTC()).Scan(&seconds, &count)
		if err == nil && count >= 3 {
			lines = append(lines, fmt.Sprintf("历史相同电量区间 %d 次 · 中位预计完成 %s", count, now.Add(time.Duration(seconds)*time.Second).Format("01-02 15:04")))
		}
	}
	return lines
}

func parsePeriod(r *http.Request, c config) (int, reportWindow, error) {
	q := r.URL.Query()
	id, err := strconv.Atoi(q.Get("car"))
	if err != nil || id < 1 || len(c.carIDs) > 0 && !c.carIDs[id] {
		return 0, reportWindow{}, fmt.Errorf("请选择有权限的车辆")
	}
	start, e := time.ParseInLocation(time.DateOnly, q.Get("from"), c.reportZone)
	last, e2 := time.ParseInLocation(time.DateOnly, q.Get("to"), c.reportZone)
	if e != nil || e2 != nil || last.Before(start) || !last.Before(start.AddDate(1, 0, 0)) {
		return 0, reportWindow{}, fmt.Errorf("日期范围需在一年以内")
	}
	return id, reportWindow{kind: monthly, start: start, end: last.AddDate(0, 0, 1)}, nil
}

func (a *adminServer) financeAPI(w http.ResponseWriter, r *http.Request, c config) {
	id, period, err := parsePeriod(r, c)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !c.on("ledger") && !c.on("stations") && !c.on("totalCost") && !c.on("savings") {
		http.Error(w, "费用功能已关闭", 400)
		return
	}
	if raw := r.URL.Query().Get("linked"); raw != "" && r.Method == "GET" {
		if !c.on("ledger") {
			w.WriteHeader(403)
			return
		}
		ids := map[int]bool{}
		for _, part := range strings.Split(raw, ",") {
			key, e := strconv.Atoi(part)
			if e != nil || key <= 0 || len(ids) >= 500 {
				w.WriteHeader(400)
				return
			}
			ids[key] = true
		}
		all, e := extras[expense](c.store, carPrefix("expense", id))
		if e != nil {
			w.WriteHeader(500)
			return
		}
		f := finance{Categories: map[string]float64{}}
		for _, item := range all {
			if ids[item.Trip] {
				f.Expenses = append(f.Expenses, item)
			}
		}
		json.NewEncoder(w).Encode(f)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if r.Method == "POST" {
		if err = editExpense(ctx, a.db, c, id, r); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}
	f, err := getFinance(ctx, a.db, c, id, period)
	if err != nil {
		http.Error(w, "无法读取费用", 500)
		return
	}
	json.NewEncoder(w).Encode(f)
}
