package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	sentryBucket      = []byte("sentry_loss")
	standbyBucket     = []byte("standby_loss")
	sentReportsBucket = []byte("report_delivery")
	quietBucket       = []byte("quiet_events")
)

type usageStore struct {
	chargingNames journalPlaces
	db            *bolt.DB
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
		for _, name := range [][]byte{settingsBucket, extrasBucket, sentryBucket, standbyBucket, sentReportsBucket, quietBucket, tripMapsBucket, outboxBucket, deliveryBucket, parkingBucket} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		db.Close()
		return nil, err
	}
	return &usageStore{db: db}, nil
}

func (s *usageStore) recordQuiet(item event) error {
	return s.db.Update(func(tx *bolt.Tx) error { return recordQuietTx(tx, item) })
}
func recordQuietTx(tx *bolt.Tx, item event) error {
	key := append(sentryKey(item.observedAt, item.carID), item.kind...)
	bucket := tx.Bucket(quietBucket)
	var count uint64 = 1
	if previous := bucket.Get(key); previous != nil {
		count += binary.BigEndian.Uint64(previous)
	}
	return bucket.Put(key, binary.BigEndian.AppendUint64(nil, count))
}

func (s *usageStore) quietTotals(w reportWindow, selected map[int]bool) (map[quietCount]int, error) {
	out := make(map[quietCount]int)
	lower := sentryKey(w.start, 0)
	until := binary.BigEndian.Uint64(sentryKey(w.end, 0))
	err := s.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(quietBucket).Cursor()
		for key, value := cursor.Seek(lower); key != nil && binary.BigEndian.Uint64(key) < until; key, value = cursor.Next() {
			id := int(binary.BigEndian.Uint64(key[8:16]))
			if len(selected) == 0 || selected[id] {
				out[quietCount{id, string(key[16:])}] += int(binary.BigEndian.Uint64(value))
			}
		}
		return nil
	})
	return out, err
}

func sentryKey(at time.Time, carID int) []byte {
	key := make([]byte, 16)
	// The sign bit makes lexicographic order match chronological order.
	binary.BigEndian.PutUint64(key, uint64(at.UnixNano())^(1<<63))
	binary.BigEndian.PutUint64(key[8:], uint64(carID))
	return key
}

func (s *usageStore) recordParkingDrain(at time.Time, carID, points int, standby bool, rangeDelta *float64) error {
	bucket := sentryBucket
	if standby {
		bucket = standbyBucket
	}
	value := []byte{byte(points)}
	if rangeDelta != nil {
		value = binary.BigEndian.AppendUint64(value, math.Float64bits(*rangeDelta))
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put(sentryKey(at, carID), value)
	})
}

func (s *usageStore) sentryTotals(start, end time.Time, selected map[int]bool) (map[int]int, error) {
	totals, err := s.parkingDrainTotals(start, end, selected, sentryBucket)
	return parkingDrainPoints(totals), err
}

type parkingDrainTotal struct {
	points, rangePoints int
	rangeKM             float64
}

func parkingDrainPoints(totals map[int]parkingDrainTotal) map[int]int {
	points := make(map[int]int, len(totals))
	for id, total := range totals {
		points[id] = total.points
	}
	return points
}

func (s *usageStore) parkingDrainTotals(start, end time.Time, selected map[int]bool, bucket []byte) (map[int]parkingDrainTotal, error) {
	out := make(map[int]parkingDrainTotal)
	lower, upper := sentryKey(start, 0), sentryKey(end, 0)
	until := binary.BigEndian.Uint64(upper)
	err := s.db.View(func(tx *bolt.Tx) error {
		cursor := tx.Bucket(bucket).Cursor()
		for key, value := cursor.Seek(lower); key != nil && binary.BigEndian.Uint64(key) < until; key, value = cursor.Next() {
			id := int(binary.BigEndian.Uint64(key[8:]))
			if len(selected) == 0 || selected[id] {
				points := int(value[0])
				total := out[id]
				total.points += points
				// Existing records contain only the first byte, the battery percentage points.
				if len(value) == 9 {
					total.rangePoints += points
					total.rangeKM += math.Float64frombits(binary.BigEndian.Uint64(value[1:]))
				}
				out[id] = total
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
