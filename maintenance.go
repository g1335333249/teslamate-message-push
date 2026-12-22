package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
)

var startedAt = time.Now()
var stats struct {
	hub                                      atomic.Pointer[settingsHub]
	requests, failed, queries, elapsed, slow atomic.Int64
}

func collecting(key string) bool {
	h := stats.hub.Load()
	return h != nil && h.latest.Load().on(key)
}

func timedQuery(start time.Time) {
	if !collecting("dbStats") {
		return
	}
	duration := time.Since(start)
	stats.queries.Add(1)
	stats.elapsed.Add(duration.Microseconds())
	if duration >= time.Second {
		stats.slow.Add(1)
	}
}

type auditEntry struct {
	At             time.Time
	Action, Source string
}

func (c config) audit(r *http.Request, action string) {
	if c.store == nil || !c.on("audit") {
		return
	}
	now := time.Now().In(c.reportZone)
	address := "本地"
	if pair, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		ip := pair.Addr().Unmap()
		bits := 48
		if ip.Is4() {
			bits = 24
		}
		address = netip.PrefixFrom(ip, bits).Masked().String()
	}
	if err := putExtra(c.store, fmt.Sprintf("audit/%020d", now.UnixNano()), auditEntry{now, action, address}); err != nil {
		log.Print("后台操作记录写入失败")
	}
}

func systemInfo(c config) map[string]any {
	info := map[string]any{"version": version, "minutes": int(time.Since(startedAt).Minutes())}
	if c.on("apiStats") {
		info["requests"] = stats.requests.Load()
		info["failures"] = stats.failed.Load()
	}
	if c.on("dbStats") {
		count := stats.queries.Load()
		info["count"] = count
		info["avg"] = float64(stats.elapsed.Load()) / float64(max(1, count)) / 1000
		info["slow"] = stats.slow.Load()
	}
	if c.on("audit") {
		var entries []auditEntry
		_ = c.store.db.View(func(tx *bolt.Tx) error {
			cursor := tx.Bucket(extrasBucket).Cursor()
			k, _ := cursor.Seek([]byte("audit0"))
			var v []byte
			if k == nil {
				k, v = cursor.Last()
			} else {
				k, v = cursor.Prev()
			}
			for ; bytes.HasPrefix(k, []byte("audit/")) && len(entries) < 100; k, v = cursor.Prev() {
				var e auditEntry
				if json.Unmarshal(v, &e) == nil {
					entries = append(entries, e)
				}
			}
			return nil
		})
		info["audit"] = entries
	}
	return info
}

func cleanHistory(c config, now time.Time) error {
	before := now.AddDate(0, 0, -int(c.number("keepDays")))
	dedupBefore := minTime(before, now.Add(-c.retryTTL-time.Hour))
	return c.store.db.Update(func(tx *bolt.Tx) error {
		for _, bucket := range [][]byte{tripMapsBucket, deliveryBucket, extrasBucket} {
			b := tx.Bucket(bucket)
			var purge [][]byte
			err := b.ForEach(func(k, v []byte) error {
				var stale bool
				key := string(k)
				switch {
				case bytes.Equal(bucket, tripMapsBucket) || strings.HasPrefix(key, "revoked/"):
					token := strings.TrimPrefix(key, "revoked/")
					if len(token) >= 16 {
						n, e := strconv.ParseInt(token[:16], 16, 64)
						stale = e == nil && n <= now.Unix()
					}
				case bytes.Equal(bucket, deliveryBucket):
					var r deliveryRecord
					stale = json.Unmarshal(v, &r) == nil && r.Status != "重试中" && r.Updated.Before(before)
				case strings.HasPrefix(key, "stop/"):
					var r cachedStop
					stale = json.Unmarshal(v, &r) == nil && !now.Before(r.Expires)
				case strings.HasPrefix(key, "once/"), strings.HasPrefix(key, "seen/"):
					n, e := strconv.ParseInt(string(v), 10, 64)
					stale = e == nil && n < dedupBefore.Unix()
				case strings.HasPrefix(key, "audit/"), strings.HasPrefix(key, "tyres/"), strings.HasPrefix(key, "sentry/"), strings.HasPrefix(key, "parking/"):
					var r struct{ At, End time.Time }
					if json.Unmarshal(v, &r) == nil {
						t := laterTime(r.At, r.End)
						stale = !t.IsZero() && t.Before(before)
					}
				}
				if stale {
					purge = append(purge, bytes.Clone(k))
				}
				return nil
			})
			if err != nil {
				return err
			}
			for _, k := range purge {
				if err := b.Delete(k); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func checkVersion(ctx context.Context, c config, now time.Time) error {
	if len(version) != 40 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/g1335333249/teslamate-message-push/compare/"+version+"...main", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("GitHub HTTP %d", res.StatusCode)
	}
	var cmp struct {
		Status  string
		Commits []struct{ SHA string }
	}
	if err := json.NewDecoder(res.Body).Decode(&cmp); err != nil {
		return err
	}
	if cmp.Status != "ahead" || len(cmp.Commits) == 0 {
		return nil
	}
	sha := cmp.Commits[len(cmp.Commits)-1].SHA
	if raw, e := hex.DecodeString(sha); e != nil || len(raw) != 20 {
		return fmt.Errorf("版本号无效")
	}
	card := newTeslaMateCard("有新版本可用", "blue")
	card.Elements = append(card.Elements, cardNote("当前 "+version[:8]+" → "+sha[:8]+"，可在服务目录执行 ./update.sh"))
	c.notifyOnce(vehicleSnapshot{}, sha, "updates", "", now, &card)
	return nil
}

func runMaintenance(ctx context.Context, base config, db *sql.DB) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var checked, cleaned time.Time
	interrupted := true
	for ctx.Err() == nil {
		c := base.current()
		now := time.Now().In(c.reportZone)
		if c.on("clean") && now.Sub(cleaned) > 24*time.Hour {
			if err := cleanHistory(c, now); err != nil {
				log.Printf("历史清理失败: %v", err)
			} else {
				cleaned = now
			}
		}
		if c.on("updates") && now.Sub(checked) > 6*time.Hour {
			checked = now
			if err := checkVersion(ctx, c, now); err != nil {
				log.Printf("版本检查失败: %v", err)
			}
		}
		if db != nil && c.on("recover") {
			if !c.health.healthy(healthMQTT) {
				interrupted = true
			} else {
				if err := reconcile(ctx, db, c, now, interrupted); err != nil {
					log.Printf("补发检查失败: %v", err)
					interrupted = true
				} else {
					interrupted = false
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
