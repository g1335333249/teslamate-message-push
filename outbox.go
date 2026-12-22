package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

var outboxBucket = []byte("vehicle_notifications_v1")

type eventOutbox struct {
	store       *usageStore
	destination [32]byte
	wake        chan struct{}
	live        sync.Map
}

func newEventOutbox(store *usageStore, webhook string) *eventOutbox {
	return &eventOutbox{store: store, destination: sha256.Sum256([]byte(webhook)), wake: make(chan struct{}, 1)}
}

// Sort by destination, next delivery time and sequence. A delayed retry must
// never block a new safety alert. A new webhook cannot inherit the old queue.
func (q *eventOutbox) key(at time.Time, seq uint64) []byte {
	k := binary.BigEndian.AppendUint64(q.destination[:], uint64(at.UnixNano()))
	return binary.BigEndian.AppendUint64(k, seq)
}

func (q *eventOutbox) enqueue(item event) error { return q.enqueueUnique(item, "") }
func (q *eventOutbox) enqueueUnique(item event, marker string) error {
	data, err := json.Marshal(queuePayload(item))
	if err != nil {
		return err
	}
	var seq uint64
	err = q.store.db.Update(func(tx *bolt.Tx) error {
		if marker != "" {
			records := tx.Bucket(extrasBucket)
			if records.Get([]byte(marker)) != nil {
				return nil
			}
			if err := records.Put([]byte(marker), []byte(fmt.Sprint(item.observedAt.Unix()))); err != nil {
				return err
			}
		}
		if item.kind == driveEnd || item.kind == chargeEnd {
			at := item.occurredAt
			if at.IsZero() {
				at = item.observedAt
			}
			if e := tx.Bucket(extrasBucket).Put(q.observedKey(item.carID, item.kind, at), []byte(fmt.Sprint(at.Unix()))); e != nil {
				return e
			}
		}
		b := tx.Bucket(outboxBucket)
		var err error
		seq, err = b.NextSequence()
		if err != nil {
			return err
		}
		if item.route != nil && item.route.live != nil {
			q.live.Store(seq, item.route.live)
		}
		return b.Put(q.key(item.observedAt, seq), data)
	})
	if err != nil {
		q.live.Delete(seq)
		return err
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

func (q *eventOutbox) next(now time.Time) ([]byte, queuedNotification, error) {
	var key []byte
	var n queuedNotification
	err := q.store.db.View(func(tx *bolt.Tx) error {
		k, data := tx.Bucket(outboxBucket).Cursor().Seek(q.destination[:])
		if len(k) != 48 || !bytes.HasPrefix(k, q.destination[:]) || binary.BigEndian.Uint64(k[32:]) > uint64(now.UnixNano()) {
			return nil
		}
		key = bytes.Clone(k)
		return json.Unmarshal(data, &n)
	})
	return key, n, err
}

func (q *eventOutbox) finish(key []byte, n queuedNotification, digest bool, deliveryErr error, now time.Time) error {
	return q.complete(key, n, digest, deliveryErr, now, "")
}
func (q *eventOutbox) complete(key []byte, n queuedNotification, digest bool, deliveryErr error, now time.Time, status string) error {
	seq := binary.BigEndian.Uint64(key[40:])
	var data []byte
	if deliveryErr != nil {
		n.Failures++
		n.LastError = deliveryErr.Error()
		n.RetryAt = now.Add(min(time.Hour, 30*time.Second<<min(n.Failures-1, 7)))
		var err error
		data, err = json.Marshal(n)
		if err != nil {
			return err
		}
	}
	err := q.store.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(outboxBucket)
		if err := b.Delete(key); err != nil {
			return err
		}
		if status == "" {
			status = "已发送"
			if digest {
				status = "已汇总"
			}
			if deliveryErr != nil {
				status = "重试中"
			}
		}
		if err := q.record(tx, seq, n, status, now); err != nil {
			return err
		}
		if deliveryErr != nil {
			return b.Put(q.key(n.RetryAt, seq), data)
		}
		if digest {
			return recordQuietTx(tx, event{kind: n.Kind, carID: n.CarID, observedAt: n.At})
		}
		return nil
	})
	if err == nil {
		q.live.Delete(seq)
	}
	return err
}

func (q *eventOutbox) deliver(ctx context.Context, key []byte, n *queuedNotification, cfg config, db *sql.DB, f feishu) (bool, error) {
	if n.Kind != "updates" && len(cfg.carIDs) > 0 && !cfg.carIDs[n.CarID] {
		n.skipped = true
		return false, nil
	}
	handle, _ := q.live.Load(binary.BigEndian.Uint64(key[40:]))
	live, _ := handle.(*liveTripMap)
	item := n.event(cfg, live)
	if item.charge != nil {
		if db != nil {
			queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := addChargeDetails(queryCtx, db, item.carID, item.charge)
			if err == nil {
				analyzeCharge(queryCtx, db, item.charge, cfg)
			}
			cancel()
			if err != nil {
				log.Printf("read charging session for car %d: %v", item.carID, err)
			}
		}
		if item.charge.interrupted() && cfg.eventEnabled(chargeInterrupted) {
			n.Kind = chargeInterrupted
			item.kind = n.Kind
		}
	}
	if !cfg.enabled(n.Kind) {
		n.skipped = true
		return false, nil
	}
	switch cfg.quiet.action(n.Kind, n.CarID, n.At.In(cfg.reportZone)) {
	case "digest":
		return true, nil
	case "mute":
		n.skipped = true
		return false, nil
	}
	sendApple(ctx, cfg, *n)
	if n.Card == nil {
		if db != nil && item.tripMetrics != nil {
			queryCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			err := enrichDrive(queryCtx, db, item.carID, item.route, item.tripMetrics)
			cancel()
			if err != nil {
				log.Printf("read trip metrics for car %d: %v", item.carID, err)
			}
		}
		var card feishuCard
		if item.route != nil {
			var err error
			card, err = f.tripCard(ctx, item, cfg.mapStyle, false)
			if err != nil {
				return false, err
			}
		} else {
			card = formatVehicleAlert(item)
		}
		if item.route != nil && cfg.on("privacy") {
			n.LocationHidden = true
		}
		n.Card, n.Trip, n.Charge = &card, nil, nil
	}
	card := *n.Card
	// Recheck privacy on each delivery. Never persist the station in a retry payload.
	switch n.Kind {
	case chargeStart, chargeEnd, chargeInterrupted, chargePowerDrop, chargeLevel:
		if !n.LocationHidden && !n.At.IsZero() && showChargePlace(cfg.current()) {
			place := chargePlaceAt(ctx, db, cfg, item.carID, n.At)
			if place != "" {
				card.Elements = append([]cardElement(nil), card.Elements...)
				appendChargePlace(&card, place)
			}
		}
	}
	if cfg.on("privacy") && !n.LocationHidden && (item.kind == geofenceChange || item.kind == navigationLowBattery || item.kind == parkingSummary || n.Failures > 0 && (item.kind == driveStart || item.kind == driveEnd)) {
		card = newTeslaMateCard(labelFor(item.kind), "orange")
		card.Elements = []cardElement{cardNote("已按隐私设置隐藏地点信息")}
	}
	if n.Failures > 0 || time.Since(n.At) > time.Minute {
		card.Elements = append([]cardElement{cardNote("延迟投递 · 记录于 " + n.At.In(cfg.reportZone).Format("2006-01-02 15:04:05"))}, card.Elements...)
	}
	if !n.PrimaryDone {
		if err := f.sendCard(ctx, card); err != nil {
			return false, err
		}
		n.PrimaryDone = true
	}
	for _, chat := range cfg.targets(n.CarID, n.Kind) {
		if n.SentGroups[chat] {
			continue
		}
		if err := f.images.sendGroup(ctx, chat, key[40:], card); err != nil {
			return false, err
		}
		if n.SentGroups == nil {
			n.SentGroups = map[string]bool{}
		}
		n.SentGroups[chat] = true
	}
	return false, nil
}

func (q *eventOutbox) run(ctx context.Context, cfg config, db *sql.DB, f feishu, health *healthMonitor) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		cfg := cfg.current()
		key, n, err := q.next(time.Now())
		if err == nil && key != nil {
			if cfg.retryTTL > 0 && time.Since(laterTime(n.At, n.Requeued)) >= cfg.retryTTL {
				err = q.complete(key, n, false, nil, time.Now(), "已过期")
				if err != nil {
					log.Printf("archive expired delivery: %v", err)
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
					}
				}
				continue
			}
			digest, deliveryErr := q.deliver(ctx, key, &n, cfg, db, f)
			if ctx.Err() != nil {
				return
			}
			if deliveryErr != nil {
				log.Printf("delivery failed for car %d (%s), retry %d queued: %v", n.CarID, n.Kind, n.Failures+1, deliveryErr)
			}
			status := ""
			if n.skipped {
				status = "已跳过"
			} else if !digest {
				health.observe(fmt.Sprintf("车辆 #%d 消息投递", n.CarID), deliveryErr == nil, time.Now())
			}
			err = q.complete(key, n, digest, deliveryErr, time.Now(), status)
			if err == nil {
				continue
			}
		}
		if err != nil {
			log.Printf("vehicle notification queue: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-q.wake:
		}
	}
}
