package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

func (q *eventOutbox) cursorKey() []byte { return []byte(fmt.Sprintf("heartbeat/%x", q.destination)) }

func (q *eventOutbox) observedKey(id int, kind string, at time.Time) []byte {
	return []byte(fmt.Sprintf("seen/%x/%d/%s/%012d", q.destination, id, kind, at.Unix()))
}

func (q *eventOutbox) alreadyQueued(id int, kind string, end time.Time) (bool, error) {
	found := false
	err := q.store.db.View(func(tx *bolt.Tx) error {
		key, _ := tx.Bucket(extrasBucket).Cursor().Seek(q.observedKey(id, kind, end.Add(-45*time.Second)))
		found = key != nil && bytes.Compare(key, q.observedKey(id, kind, end.Add(90*time.Second))) <= 0
		return nil
	})
	return found, err
}

// Limit historical reads to real connection gaps. A first opt-in starts at
// the current time. Advance only after every matching record is durable.
func reconcile(ctx context.Context, db *sql.DB, c config, now time.Time, interrupted bool) error {
	q := c.outbox
	key := q.cursorKey()
	var start time.Time
	if err := q.store.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(extrasBucket).Get(key)
		if raw != nil {
			n, e := strconv.ParseInt(string(raw), 10, 64)
			if e != nil {
				return e
			}
			start = time.Unix(n, 0)
		}
		return nil
	}); err != nil {
		return err
	}
	if interrupted && !start.IsZero() && start.Before(now) {
		start = laterTime(start, now.Add(-c.retryTTL))
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		rows, err := db.QueryContext(ctx, `SELECT * FROM (
 SELECT id,car_id,start_date,end_date,'drive_end' AS kind,distance AS amount FROM drives WHERE end_date>$1 AND end_date<=$2
 UNION ALL SELECT id,car_id,start_date,end_date,'charge_end',charge_energy_added FROM charging_processes WHERE end_date>$1 AND end_date<=$2
 ) completed WHERE ($3::int[] IS NULL OR car_id=ANY($3)) ORDER BY end_date`, start.UTC(), now.UTC(), sqlIDs(c.carIDs))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, car int
			var from, to time.Time
			var kind string
			var amount sql.NullFloat64
			if err := rows.Scan(&id, &car, &from, &to, &kind, &amount); err != nil {
				return err
			}
			if !c.enabled(kind) {
				continue
			}
			seen, err := q.alreadyQueued(car, kind, to)
			if err != nil {
				return err
			}
			if seen {
				continue
			}
			card := newTeslaMateCard(labelFor(kind)+" · 断线补发", "blue")
			text := fmt.Sprintf("车辆 #%d · %s → %s", car, from.In(c.reportZone).Format("01-02 15:04"), to.In(c.reportZone).Format("01-02 15:04"))
			if amount.Valid {
				unit := "行驶 %.2f km"
				if kind == chargeEnd {
					unit = "充入 %.2f kWh"
				}
				text += "\n" + fmt.Sprintf(unit, amount.Float64)
			}
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(text)})
			marker := fmt.Sprintf("once/%x/recover/%s/%d", q.destination, kind, id)
			if err := q.enqueueUnique(event{custom: &card, kind: kind, carID: car, observedAt: to, zone: c.reportZone}, marker); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return putExtra(c.store, string(key), now.Unix())
}
