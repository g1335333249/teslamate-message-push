package main

import (
	"context"
	"log"
	"sync"
	"time"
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
			}
		}()
	}
	workers.Wait()
}
