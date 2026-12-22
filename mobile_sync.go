package main

import (
	"bytes"
	"encoding/json"
	bolt "go.etcd.io/bbolt"
	"net/http"
	"strconv"
	"time"
)

type personalCopy struct {
	Revision int
	Saved    string
	Data     map[string]json.RawMessage
}

func personalAPI(w http.ResponseWriter, r *http.Request, c config) {
	id, e := strconv.Atoi(r.URL.Query().Get("car"))
	if e != nil || id < 1 || len(c.carIDs) > 0 && !c.carIDs[id] || !c.on("personalSync") || c.store == nil {
		w.WriteHeader(403)
		return
	}
	key := []byte(carPrefix("personal", id) + "snapshot")
	var incoming, copy personalCopy
	write := r.Method == "POST"
	if write {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		if dec.Decode(&incoming) != nil || len(incoming.Data) == 0 {
			w.WriteHeader(400)
			return
		}
		for name := range incoming.Data {
			switch name {
			case "profile", "care", "stars", "favorites", "monthlyBudget", "valuation":
			default:
				w.WriteHeader(400)
				return
			}
		}
	}
	conflict := false
	read := func(tx *bolt.Tx) error {
		bucket := tx.Bucket(extrasBucket)
		if raw := bucket.Get(key); raw != nil {
			if err := json.Unmarshal(raw, &copy); err != nil {
				return err
			}
		}
		if !write {
			return nil
		}
		if copy.Revision != incoming.Revision {
			conflict = true
			return nil
		}
		copy = personalCopy{copy.Revision + 1, time.Now().UTC().Format(time.RFC3339), incoming.Data}
		raw, err := json.Marshal(copy)
		if err != nil {
			return err
		}
		return bucket.Put(key, raw)
	}
	if write {
		e = c.store.db.Update(read)
	} else {
		e = c.store.db.View(read)
	}
	if e != nil {
		w.WriteHeader(500)
		return
	}
	if conflict {
		http.Error(w, "其他设备已更新，请刷新后再操作", 409)
		return
	}
	json.NewEncoder(w).Encode(copy)
}

// Do not delete a rotated push token while handling an earlier APNs response.
func dropActivity(s *usageStore, device activityDevice) {
	_ = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(extrasBucket)
		key := []byte("activity/" + device.ID)
		raw, _ := json.Marshal(device)
		if bytes.Equal(b.Get(key), raw) {
			return b.Delete(key)
		}
		return nil
	})
}
