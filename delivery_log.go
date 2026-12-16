package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	bolt "go.etcd.io/bbolt"
)

var deliveryBucket = []byte("notification_log_v1")

type deliveryRecord struct {
	ID                  uint64
	Car                 int
	Kind, Status, Error string
	At, Updated, Retry  time.Time
	Failures            int
	Payload             *queuedNotification `json:",omitempty"`
}

func (q *eventOutbox) logKey(id uint64) []byte {
	return binary.BigEndian.AppendUint64(q.destination[:], id)
}
func (q *eventOutbox) record(tx *bolt.Tx, id uint64, n queuedNotification, status string, now time.Time) error {
	b := tx.Bucket(deliveryBucket)
	record := deliveryRecord{ID: id, Car: n.CarID, Kind: n.Kind, Status: status, At: n.At, Updated: now, Failures: n.Failures}
	if status == "重试中" {
		record.Retry = n.RetryAt
		record.Error = n.LastError
	}
	if status == "已过期" {
		record.Payload = &n
		record.Error = n.LastError
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err = b.Put(q.logKey(id), data); err != nil {
		return err
	}
	// Keep the last 500 notification sequence numbers per destination.
	c := b.Cursor()
	k, _ := c.Seek(q.logKey(^uint64(0)))
	if k == nil {
		k, _ = c.Last()
	} else {
		k, _ = c.Prev()
	}
	if !bytes.HasPrefix(k, q.destination[:]) {
		return nil
	}
	high := binary.BigEndian.Uint64(k[32:])
	if high <= 500 {
		return nil
	}
	for k, _ := c.Seek(q.destination[:]); bytes.HasPrefix(k, q.destination[:]) && binary.BigEndian.Uint64(k[32:]) <= high-500; k, _ = c.Next() {
		if err := c.Delete(); err != nil {
			return err
		}
	}
	return nil
}
func (q *eventOutbox) records(selected map[int]bool) (out []deliveryRecord, err error) {
	err = q.store.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(deliveryBucket).Cursor()
		k, v := c.Seek(q.logKey(^uint64(0)))
		if k == nil {
			k, v = c.Last()
		} else {
			k, v = c.Prev()
		}
		for ; bytes.HasPrefix(k, q.destination[:]); k, v = c.Prev() {
			var r deliveryRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			if r.Kind != "updates" && len(selected) > 0 && !selected[r.Car] {
				continue
			}
			r.Payload = nil
			out = append(out, r)
		}
		return nil
	})
	return
}

var errCannotRetry = errors.New("消息不可重发或已进入队列")

func (q *eventOutbox) requeue(id uint64, selected map[int]bool, now time.Time) error {
	err := q.store.db.Update(func(tx *bolt.Tx) error {
		var r deliveryRecord
		if json.Unmarshal(tx.Bucket(deliveryBucket).Get(q.logKey(id)), &r) != nil || r.Kind != "updates" && len(selected) > 0 && !selected[r.Car] {
			return errCannotRetry
		}
		b := tx.Bucket(outboxBucket)
		var n queuedNotification
		switch r.Status {
		case "重试中":
			if !r.Retry.After(now) {
				return errCannotRetry
			}
			key := q.key(r.Retry, id)
			if json.Unmarshal(b.Get(key), &n) != nil {
				return errCannotRetry
			}
			if err := b.Delete(key); err != nil {
				return err
			}
		case "已过期":
			if r.Payload == nil {
				return errCannotRetry
			}
			n = *r.Payload
		default:
			return errCannotRetry
		}
		n.Requeued = now
		data, err := json.Marshal(n)
		if err != nil {
			return err
		}
		if err = b.Put(q.key(now, id), data); err != nil {
			return err
		}
		return q.record(tx, id, n, "等待重发", now)
	})
	if err == nil {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
	return err
}
