package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	bolt "go.etcd.io/bbolt"
	"math"
	"strconv"
	"strings"
	"time"
)

func (a adjustments) valid() bool {
	if a.Rate != "" {
		rate, e := strconv.ParseFloat(a.Rate, 64)
		if e != nil || !(rate >= 0 && rate < 1e9) || len(a.Rate) > 22 {
			return false
		}
	}
	return a.Service >= 0 && a.Service < 1e9 && a.Parking >= 0 && a.Parking < 1e9 && a.Discount >= 0 && a.Discount < 1e9 && (a.Basis == "" || a.Basis == "Used" || a.Basis == "Added")
}

// Validate the complete set against TeslaMate before a single local write transaction.
func batchCharges(ctx context.Context, db *sql.DB, c config, id int, items []expense) error {
	if !c.on("ledger") || db == nil || len(items) == 0 || len(items) > 100 {
		return fmt.Errorf("每次可补录 1–100 条")
	}
	ids := map[int]bool{}
	for _, e := range items {
		if e.Session <= 0 || ids[e.Session] || !(e.Amount >= 0 && e.Amount < 1e9) || e.Extras != nil && !e.Extras.valid() {
			return fmt.Errorf("重复记录或金额无效")
		}
		ids[e.Session] = true
	}
	rows, err := db.QueryContext(ctx, `SELECT id,end_date FROM charging_processes WHERE car_id=$1 AND id=ANY($2::int[]) AND cost IS NULL AND end_date IS NOT NULL`, id, sqlIDs(ids))
	if err != nil {
		return fmt.Errorf("无法核验充电记录")
	}
	defer rows.Close()
	dates := map[int]string{}
	for rows.Next() {
		var session int
		var end time.Time
		if err := rows.Scan(&session, &end); err != nil {
			return fmt.Errorf("读取失败")
		}
		dates[session] = end.In(c.reportZone).Format(time.DateOnly)
	}
	if rows.Err() != nil || len(dates) != len(ids) {
		return fmt.Errorf("记录已变化，请刷新")
	}
	return c.store.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(extrasBucket)
		for _, item := range items {
			e := expense{Category: "充电", ID: fmt.Sprintf("charge-%d", item.Session), Day: dates[item.Session], Car: id, Session: item.Session, Amount: math.Round(item.Amount*100) / 100, Extras: item.Extras}
			key := []byte(carPrefix("expense", id) + e.ID)
			if b.Get(key) != nil {
				return fmt.Errorf("包含已补录记录，请刷新")
			}
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if err = b.Put(key, raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func nextDue(at time.Time, interval, day int) time.Time {
	first := at.AddDate(0, interval, 1-at.Day())
	return first.AddDate(0, 0, min(day, first.AddDate(0, 1, -1).Day())-1)
}

func postDue(c config, id int, today time.Time) error {
	rules, err := extras[expense](c.store, carPrefix("rule", id))
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if rule.Day > today.Format(time.DateOnly) {
			continue
		}
		key := []byte(carPrefix("rule", id) + rule.ID)
		var posted int
		err = c.store.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(extrasBucket)
			raw := b.Get(key)
			if raw == nil {
				return nil
			}
			var current expense
			if json.Unmarshal(raw, &current) != nil || current.Interval != 1 && current.Interval != 12 || current.Session < 1 || current.Session > 31 || strings.Contains(current.ID, "/") {
				return fmt.Errorf("无效周期")
			}
			d, err := time.ParseInLocation(time.DateOnly, current.Day, c.reportZone)
			if err != nil {
				return err
			}
			for !d.After(today) {
				e := current
				e.ID = "auto-" + current.ID + "-" + d.Format(time.DateOnly)
				e.Session = 0
				e.Interval = 0
				e.Day = d.Format(time.DateOnly)
				data, err := json.Marshal(e)
				if err != nil {
					return err
				}
				if err = b.Put([]byte(carPrefix("expense", id)+e.ID), data); err != nil {
					return err
				}
				posted++
				d = nextDue(d, current.Interval, current.Session)
			}
			current.Day = d.Format(time.DateOnly)
			data, err := json.Marshal(current)
			if err != nil {
				return err
			}
			return b.Put(key, data)
		})
		if err != nil {
			return err
		}
		if posted > 0 && c.on("billNotice") && c.outbox != nil {
			c.notifyOnce(vehicleSnapshot{id: id}, rule.ID+"-"+rule.Day, "billNotice", fmt.Sprintf("周期费用已入账 %d 笔，详情请在行迹账本查看。", posted), time.Now().In(c.reportZone), nil)
		}
	}
	return nil
}
