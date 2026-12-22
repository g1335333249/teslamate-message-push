package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Match previously resolved addresses before filtering the journal. Never send
// an entire year's worth of locations to a geocoder for a text search.
type journalStop struct {
	car, drive int
	at         int64
	end        bool
}

type journalPlaces struct {
	mu    sync.Mutex
	names map[journalStop]string
}

func (d *historicalDrive) stop(end bool) journalStop {
	at := d.start
	if end {
		at = d.end
	}
	return journalStop{d.carID, d.id, at.UnixMicro(), end}
}

func (p *journalPlaces) restore(samples []driveSample) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range samples {
		d := &samples[i]
		if d.origin == "" {
			d.origin = p.names[d.stop(false)]
		}
		if d.destination == "" {
			d.destination = p.names[d.stop(true)]
		}
	}
}

// Only requests for the visible page reach this point. Coalesce identical
// stops (e.g. one drive ends where the next begins), cap parallelism and
// return partial results on a slow or unavailable geocoder.
func (p *journalPlaces) resolve(ctx context.Context, c config, drives []historicalDrive) {
	client := c.mapStyle.amap
	if client == nil || c.on("privacy") || !c.on("maps") {
		return
	}
	type missing struct {
		key  journalStop
		name *string
	}
	pending := make(map[coordinate][]missing)
	var order []coordinate
	add := func(key journalStop, name *string, fix *gpsFix) {
		if *name != "" || fix == nil || gcj02(fix.point) == fix.point {
			return
		}
		if _, ok := pending[fix.point]; !ok {
			order = append(order, fix.point)
		}
		pending[fix.point] = append(pending[fix.point], missing{key, name})
	}
	for i := range drives {
		d := &drives[i]
		add(d.stop(false), &d.origin, d.route.first)
		add(d.stop(true), &d.destination, d.route.last)
	}
	if len(order) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	var warn sync.Once
	jobs := make(chan coordinate, len(order))
	for _, point := range order {
		jobs <- point
	}
	close(jobs)
	for range min(3, len(order)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for point := range jobs {
				if ctx.Err() != nil || c.current().on("privacy") {
					return
				}
				address, err := client.address(ctx, point)
				if err != nil && ctx.Err() == nil {
					warn.Do(func() { log.Printf("journal address lookup unavailable: %v", err) })
				}
				if err != nil || address == "" {
					continue
				}
				p.mu.Lock()
				if p.names == nil || len(p.names) >= 1024 {
					p.names = make(map[journalStop]string)
				}
				for _, stop := range pending[point] {
					*stop.name = address
					p.names[stop.key] = address
				}
				p.mu.Unlock()
				if cfg := c.current(); cfg.on("addressCache") && !cfg.on("privacy") && cfg.store != nil {
					for _, item := range pending[point] {
						if err := putExtra(cfg.store, item.key.storeKey(), cachedStop{address, time.Now().Add(90 * 24 * time.Hour)}); err != nil {
							warn.Do(func() { log.Print("journal cache write failed") })
						}
					}
				}
			}
		}()
	}
	workers.Wait()
}

type cachedStop struct {
	Name    string
	Expires time.Time
}

func (k journalStop) storeKey() string {
	return fmt.Sprintf("stop/%d/%d/%d/%t", k.car, k.drive, k.at, k.end)
}
func restoreStops(s *usageStore, samples []driveSample, now time.Time) {
	if s == nil {
		return
	}
	_ = s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(extrasBucket)
		apply := func(k journalStop, dest *string) {
			if *dest != "" {
				return
			}
			var saved cachedStop
			if raw := b.Get([]byte(k.storeKey())); raw != nil && json.Unmarshal(raw, &saved) == nil && now.Before(saved.Expires) {
				*dest = saved.Name
			}
		}
		for i := range samples {
			d := &samples[i]
			apply(d.stop(false), &d.origin)
			apply(d.stop(true), &d.destination)
		}
		return nil
	})
}
