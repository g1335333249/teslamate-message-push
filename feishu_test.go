package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFeishuWebhook(t *testing.T) {
	const secret = "test-signing-key"
	card := connectionTestCard()
	cases := []struct {
		status int
		body   string
		retry  bool
		ok     bool
	}{
		{200, `{"code":0}`, false, true},
		{200, `{"StatusCode":0}`, false, true},
		{200, `{"code":19021,"StatusCode":0}`, false, false},
		{200, `{"code":11232}`, true, false},
		{200, `{}`, false, false},
		{429, ``, true, false},
		{503, ``, true, false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d %s", tc.status, tc.body), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload feishuMessage
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("invalid body: %v", err)
				}
				digest := hmac.New(sha256.New, []byte(payload.Timestamp+"\n"+secret)).Sum(nil)
				if payload.Timestamp == "" || payload.Sign != base64.StdEncoding.EncodeToString(digest) {
					t.Error("missing or invalid signature")
				}
				if r.Method != "POST" || payload.Type != "interactive" || payload.Card == nil || payload.Card.Header.Title != card.Header.Title {
					t.Errorf("unexpected message: %+v", payload)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			retry, err := newFeishu(server.URL, secret).post(t.Context(), card)
			if retry != tc.retry || (err == nil) != tc.ok {
				t.Errorf("post returned (%v, %v), want retry=%v and success=%v", retry, err, tc.retry, tc.ok)
			}
		})
	}
}

func TestFeishuVehicleEventCards(t *testing.T) {
	level := 77
	start := time.Date(2026, 12, 10, 0, 23, 45, 0, time.UTC)
	end := start.Add(time.Hour)
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	fromRange, toRange := 420.0, 404.5
	chargeFromRange := 210.5
	wantDetails := map[string][]string{
		driveStart:           {"开始时间　2026-12-10 08:23:45", "表显续航：420.0 km"},
		driveEnd:             {"2026-12-10 08:23:45 → 09:23:45"},
		chargeStart:          {"开始时间　2026-12-10 08:23:45", "表显续航", "420.0 km"},
		chargeEnd:            {"开始时间　2026-12-10 08:23:45", "结束时间　2026-12-10 09:23:45", "210.5 → 404.5 km", "增加 194.0 km"},
		chargeInterrupted:    {"开始时间　2026-12-10 08:23:45", "中断时间　2026-12-10 09:23:45", "210.5 → 404.5 km"},
		chargePowerDrop:      {"20.0 kW", "9.0 kW", "观测时间　2026-12-10 08:23:45"},
		navigationLowBattery: {"预计到达电量", "剩余 12.5 km", "约 15 分钟"},
		lowBattery:           {"表显续航", "420.0 km"},
		updateAvailable:      {"表显续航", "420.0 km"},
		sentryEnergy:         {"表显续航", "420.0 → 404.5 km", "减少 15.5 km"},
		standbyDrain:         {"下降3%", "表显续航", "420.0 → 404.5 km", "减少 15.5 km"},
	}
	cases := []struct {
		kind, palette, title, detail string
	}{
		{chargeLevel, "blue", "", ""}, {unplugReminder, "blue", "", ""}, {parkingSummary, "blue", "", ""}, {driveStart, "blue", "", ""}, {driveEnd, "green", "", ""}, {chargeStart, "blue", "", ""},
		{chargeEnd, "green", "充电完成", "42% → 80%"}, {chargeInterrupted, "orange", "", "目标 80%"},
		{lowBattery, "red", "", ""}, {updateAvailable, "purple", "", ""}, {sentryEnergy, "orange", "", ""},
		{loggerHealth, "red", "", "车辆 #1"},
		{parkingSafety, "orange", "", "车辆未锁"}, {tirePressure, "red", "", "2.20 bar"},
		{geofenceChange, "turquoise", "到达地点", "到达 · 家"},
		{standbyDrain, "orange", "", "哨兵关闭期间"},
		{chargePowerDrop, "orange", "", "3 分钟"},
		{navigationLowBattery, "red", "", "导航目的地　家"},
	}
	if len(cases) != len(eventTitles) {
		t.Fatal("add a delivery assertion for each vehicle event")
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var message feishuMessage
				if err := json.NewDecoder(r.Body).Decode(&message); err != nil || message.Type != "interactive" || message.Card == nil {
					t.Errorf("expected a card, got %+v (%v)", message, err)
					http.Error(w, "invalid test request", http.StatusBadRequest)
					return
				}
				card := message.Card
				title := tc.title
				if title == "" {
					title = eventTitles[tc.kind]
				}
				if card.Header.Title.Content != "TeslaMate · "+title || card.Header.Template != tc.palette {
					t.Errorf("unexpected card header: %+v", card.Header)
				}
				body, err := json.Marshal(card.Elements)
				if err != nil {
					t.Error(err)
				}
				for _, detail := range append([]string{tc.detail}, wantDetails[tc.kind]...) {
					if !strings.Contains(string(body), detail) {
						t.Errorf("expected detail %q: %s", detail, body)
					}
				}
				if tc.kind == sentryEnergy {
					if len(card.Elements) != 5 || !strings.Contains(card.Elements[1].Content, "**下降3%**") ||
						!strings.Contains(card.Elements[1].Content, "1.80 kWh") || len(card.Elements[2].Columns) != 2 {
						t.Errorf("Sentry alert missing the highlighted drop or battery comparison: %+v", card.Elements)
					} else if !strings.Contains(card.Elements[2].Columns[0].Elements[0].Content, "**80%**") ||
						!strings.Contains(card.Elements[2].Columns[1].Elements[0].Content, "**77%**") {
						t.Error("Sentry alert has incorrect battery readings")
					}
				}
				fmt.Fprint(w, `{"code":0}`)
			}))
			defer server.Close()

			item := event{kind: tc.kind, carID: 1, battery: &level, ratedRangeKM: &fromRange, occurredAt: start, zone: zone}
			switch tc.kind {
			case driveEnd:
				item.route = &tripMap{started: start.Add(2 * time.Second), ended: end.Add(2 * time.Second)}
				item.tripMetrics = &tripMetrics{startAt: start, endAt: end}
			case sentryEnergy, standbyDrain:
				item.sentry = &sentryAlert{from: 80, to: 77, capacity: 60, duration: 6 * time.Hour, fromRangeKM: &fromRange, toRangeKM: &toRange}
			case chargeEnd, chargeInterrupted:
				from, target, added := 42, 80, 26.4
				item.charge = &chargeSummary{from: &from, to: &target, target: &target, added: &added, duration: 3*time.Hour + 18*time.Minute, status: "Complete"}
				item.charge.start, item.charge.end = start, end
				item.charge.startRangeKM, item.charge.endRangeKM = &chargeFromRange, &toRange
				if tc.kind == chargeInterrupted {
					item.charge.status, item.charge.to = "NoPower", &level
				}
			case parkingSafety:
				item.parking = []string{"车辆未锁", "前备厢未关"}
			case tirePressure:
				pressure := 2.2
				item.tires = []tireAlert{{wheel: "左前轮", pressure: &pressure}}
			case geofenceChange:
				item.fence = &geofenceAlert{arrived: "家"}
			case chargePowerDrop:
				item.powerDrop = &chargingPowerDrop{referenceKW: 20, currentKW: 9, duration: 3 * time.Minute}
			case navigationLowBattery:
				arrival, km, minutes := 8.0, 12.5, 15.0
				item.navigation = &activeNavigation{name: "家", arrival: &arrival, km: &km, minutes: &minutes}
			}
			if err := newFeishu(server.URL, "").sendEvent(t.Context(), item, mapStyle{lowWhKM: 150, highWhKM: 220}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
