package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	sentryBucket      = []byte("sentry_loss")
	sentReportsBucket = []byte("report_delivery")
)

type usageStore struct {
	db *bolt.DB
}

func openUsageStore(dir string) (*usageStore, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(dir, "usage.db"), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{sentryBucket, sentReportsBucket} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		db.Close()
		return nil, err
	}
	return &usageStore{db}, nil
}

func sentryKey(at time.Time, carID int) []byte {
	key := make([]byte, 16)
	// The sign bit makes lexicographic order match chronological order.
	binary.BigEndian.PutUint64(key, uint64(at.UnixNano())^(1<<63))
	binary.BigEndian.PutUint64(key[8:], uint64(carID))
	return key
}

func (s *usageStore) recordSentry(at time.Time, carID, points int) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(sentryBucket).Put(sentryKey(at, carID), []byte{byte(points)})
	})
}

func (s *usageStore) sentryTotals(start, end time.Time, selected map[int]bool) (map[int]int, error) {
	out := make(map[int]int)
	lower, upper := sentryKey(start, 0), sentryKey(end, 0)
	until := binary.BigEndian.Uint64(upper)
	err := s.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(sentryBucket).Cursor()
		for key, value := cursor.Seek(lower); key != nil && binary.BigEndian.Uint64(key) < until; key, value = cursor.Next() {
			id := int(binary.BigEndian.Uint64(key[8:]))
			if len(selected) == 0 || selected[id] {
				out[id] += int(value[0])
			}
		}
		return nil
	})
	return out, err
}

func (s *usageStore) activateReports(zone string, today time.Time) (time.Time, error) {
	var activated time.Time
	err := s.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(sentReportsBucket)
		key := []byte("activated/" + zone)
		if raw := bucket.Get(key); raw != nil {
			epoch, err := strconv.ParseInt(string(raw), 10, 64)
			if err != nil {
				return err
			}
			activated = time.Unix(epoch, 0)
			return nil
		}
		activated = today
		return bucket.Put(key, []byte(strconv.FormatInt(today.Unix(), 10)))
	})
	return activated, err
}

func reportKey(window reportWindow) []byte {
	return []byte(fmt.Sprintf("sent/%s/%s/%d", window.sendAt.Location(), window.kind, window.sendAt.Unix()))
}

func (s *usageStore) reportSent(window reportWindow) (bool, error) {
	var sent bool
	err := s.db.View(func(tx *bolt.Tx) error {
		sent = tx.Bucket(sentReportsBucket).Get(reportKey(window)) != nil
		return nil
	})
	return sent, err
}

func (s *usageStore) markReportSent(window reportWindow) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(sentReportsBucket).Put(reportKey(window), []byte{1})
	})
}
