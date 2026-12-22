package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"
)

type activityDevice struct {
	ID, Token, Mode string
	Car             int
	Until           time.Time
	Session         int64
}

func activitySession(v vehicleSnapshot) int64 {
	var at time.Time
	if v.state == "driving" && v.route != nil {
		at = v.route.started
	}
	if v.state == "charging" {
		at = v.charge.started
	}
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

func (a *adminServer) activityRegister(w http.ResponseWriter, r *http.Request, c config) {
	var d activityDevice
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&d) != nil || !installationID.MatchString(d.ID) {
		w.WriteHeader(400)
		return
	}
	key := "activity/" + d.ID
	if d.Token == "" {
		if removeExtra(c.store, key) != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
		return
	}
	if !c.on("activityPush") || !c.on("applePush") || !c.on("mobile") || d.Car < 1 || len(c.carIDs) > 0 && !c.carIDs[d.Car] {
		w.WriteHeader(403)
		return
	}
	raw, e := hex.DecodeString(d.Token)
	if e != nil || len(raw) < 32 || len(raw) > 512 || d.Mode != "driving" && d.Mode != "charging" {
		w.WriteHeader(400)
		return
	}
	if _, e := appleAuth(); e != nil {
		http.Error(w, "请检查 APNs 配置", 400)
		return
	}
	cars, connected := a.snapshots()
	for _, v := range cars {
		if !connected || v.offline || v.id != d.Car || v.state != d.Mode {
			continue
		}
		d.Session = activitySession(v)
		d.Until = time.Now().UTC().Add(8 * time.Hour)
		if putExtra(c.store, key, d) != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
		return
	}
	w.WriteHeader(409)
}

func activityPayload(d activityDevice, v vehicleSnapshot, c config, now time.Time) ([]byte, bool) {
	end := v.state != d.Mode || (d.Session != 0 && activitySession(v) != 0 && activitySession(v) != d.Session)
	state := map[string]string{"stamp": now.In(c.reportZone).Format("01-02 15:04") + " 同步", "battery": "—", "range": "—", "lock": "", "sentry": "", "detail": "", "state": "已结束"}
	if v.battery != nil {
		state["battery"] = fmt.Sprintf("%d%%", *v.battery)
	}
	if v.ratedRangeKM != nil {
		state["range"] = fmt.Sprintf("%.0f km", *v.ratedRangeKM)
	}
	aps := map[string]any{"timestamp": now.Unix(), "event": "update", "content-state": state, "stale-date": now.Add(3 * time.Minute).Unix()}
	if end {
		aps["event"] = "end"
		aps["dismissal-date"] = now.Add(time.Minute).Unix()
	} else if d.Mode == "charging" {
		state["state"] = "充电中"
		if v.charge.powerKW != nil {
			state["detail"] = fmt.Sprintf("%.1f kW", *v.charge.powerKW)
		}
		if v.charge.finishEstimate.After(now) {
			state["detail"] += " · 预计 " + v.charge.finishEstimate.In(c.reportZone).Format("15:04") + " 完成"
		}
	} else {
		state["state"] = "行驶中"
		if v.telemetry.speed != nil {
			state["detail"] = fmt.Sprintf("%.0f km/h", *v.telemetry.speed)
		}
		if n := v.nav; n != nil && n.km != nil && n.minutes != nil && c.on("maps") && !c.on("privacy") {
			state["detail"] = fmt.Sprintf("剩余 %.1f km · %.0f 分钟", *n.km, *n.minutes)
		}
	}
	raw, _ := json.Marshal(map[string]any{"aps": aps})
	return raw, end
}
func updateActivities(ctx context.Context, c config, snapshots func() ([]vehicleSnapshot, bool), now time.Time) {
	if c.store == nil {
		return
	}
	devices, err := extras[activityDevice](c.store, "activity/")
	if err != nil || len(devices) == 0 {
		return
	}
	cars, connected := snapshots()
	for _, d := range devices {
		if !d.Until.After(now) || !c.on("mobile") || !c.on("activityPush") || !c.on("applePush") || len(c.carIDs) > 0 && !c.carIDs[d.Car] {
			dropActivity(c.store, d)
			continue
		}
		if !connected {
			continue
		}
		for _, v := range cars {
			if v.id != d.Car || v.offline || v.state == "" {
				continue
			}
			a, e := appleAuth()
			if e != nil {
				return
			}
			raw, end := activityPayload(d, v, c, now)
			host := "https://api.push.apple.com"
			if a.Sandbox {
				host = "https://api.sandbox.push.apple.com"
			}
			req, e := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+d.Token, bytes.NewReader(raw))
			if e != nil {
				continue
			}
			req.Header.Set("authorization", "bearer "+a.token)
			req.Header.Set("apns-topic", a.Topic+".push-type.liveactivity")
			req.Header.Set("apns-push-type", "liveactivity")
			req.Header.Set("apns-priority", "5")
			req.Header.Set("apns-expiration", "0")
			req.Header.Set("content-type", "application/json")
			res, e := pushHTTP.Do(req)
			if e != nil {
				log.Print("live activity delivery unavailable")
				continue
			}
			res.Body.Close()
			if res.StatusCode == 410 || end && res.StatusCode == 200 {
				dropActivity(c.store, d)
			}
			if res.StatusCode != 200 {
				log.Printf("live activity APNs response %d", res.StatusCode)
			}
		}
	}
}

func runActivities(ctx context.Context, c config, snapshots func() ([]vehicleSnapshot, bool)) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			updateActivities(ctx, c.current(), snapshots, now)
		}
	}
}
