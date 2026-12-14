package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// One cache per bot session. Style and app credentials are immutable for its lifetime.
type routeImageCache struct {
	mu     sync.Mutex
	images map[[32]byte]cachedImage
}
type cachedImage struct {
	key, attribution string
	expires          time.Time
}

func historyKey(d historicalDrive, legs []energyLeg, levels []energyLevel) [32]byte {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%d:%v:%v:%v:%v:%v", d.carID, d.id, d.start, d.end, d.route.first, d.route.last, levels)
	for _, l := range legs {
		var data [33]byte
		for i, n := range []float64{l.from.point.lat, l.from.point.lon, l.to.point.lat, l.to.point.lon} {
			binary.LittleEndian.PutUint64(data[i*8:], math.Float64bits(n))
		}
		data[32] = byte(l.band)
		h.Write(data[:])
	}
	return [32]byte(h.Sum(nil))
}

func (f *feishuImages) historyImage(ctx context.Context, d historicalDrive, legs []energyLeg, levels []energyLevel, style mapStyle) (string, string, error) {
	c := f.cache
	if c == nil {
		return f.uploadRoute(ctx, d.route, legs, levels, style)
	}
	id := historyKey(d, legs, levels)
	c.mu.Lock()
	entry, ok := c.images[id]
	c.mu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.key, entry.attribution, nil
	}
	key, note, err := f.uploadRoute(ctx, d.route, legs, levels, style)
	if err != nil || strings.Contains(note, "底图暂不可用") {
		return key, note, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.images == nil {
		c.images = make(map[[32]byte]cachedImage)
	}
	if len(c.images) >= 64 {
		var oldest [32]byte
		var expiry time.Time
		for k, image := range c.images {
			if expiry.IsZero() || image.expires.Before(expiry) {
				expiry = image.expires
				oldest = k
			}
		}
		delete(c.images, oldest)
	}
	c.images[id] = cachedImage{key, note, time.Now().Add(30 * time.Minute)}
	return key, note, nil
}
