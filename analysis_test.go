package main

import (
	"encoding/json"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"math"
	"strings"
	"testing"
	"time"
)

func TestTariffAndPowerProfile(t *testing.T) {
	for _, bad := range []string{"12:00=1", "00:00=NaN", "00:00=1,00:00=2", "00:00=-1"} {
		if _, err := parseTariff(bad); err == nil {
			t.Fatal(bad)
		}
	}
	tr, err := parseTariff("00:00=0.3,08:00=0.9")
	if err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("CST", 28800)
	now := time.Date(2026, 12, 5, 23, 55, 0, 0, zone)
	if v := tr.cost(now, now.Add(10*time.Minute), 10); math.Abs(v-6) > 1e-6 {
		t.Fatal(v)
	}
	a, b, c := 10, 50, 80
	high, low, start, mid, end := 120., 60., 0., 10., 15.
	profile := profileCharge([]chargePoint{{now, &a, &high, &start}, {now.Add(5 * time.Minute), &b, &low, &mid}, {now.Add(10 * time.Minute), &c, &low, &end}}, tr, zone)
	if profile.peak != 120 || profile.tenToEighty != 10*time.Minute || profile.hours[0] == 0 || profile.hours[2] == 0 {
		t.Fatalf("%+v", profile)
	}
	if value, ok := tariffAmount(profile, &end, nil); !ok || math.Abs(value-10.5) > 1e-6 {
		t.Fatal(value)
	}
	if _, ok := tariffAmount(profile, &high, nil); ok {
		t.Fatal("partial meter data used to estimate full cost")
	}
	card := feishuCard{}
	profile.appendTo(&card)
	requireCardText(t, card, "峰值 120.0 kW", "10% → 80%", "40–60% 60.0")
}

func TestChargeMilestonesAndUnplug(t *testing.T) {
	now := time.Now()
	cfg := config{chargeLevels: map[int]bool{80: true, 90: true}, unplugDelay: 10 * time.Minute, reportZone: time.UTC}
	on := true
	base, next := 79, 90
	car := vehicle{id: 1, state: "charging", battery: &base, charge: chargeWatch{plugged: &on}}
	car.observeCharge("state", false, cfg, now)
	car.battery = &next
	alert := car.observeCharge("battery_level", false, cfg, now)
	if len(alert) != 1 {
		t.Fatalf("%+v", alert)
	}
	requireCardText(t, *queuePayload(alert[0]).Card, "80%", "90%")
	car.battery = &base
	car.observeCharge("battery_level", false, cfg, now)
	car.battery = &next
	if len(car.observeCharge("battery_level", false, cfg, now)) != 0 {
		t.Fatal("duplicate milestone")
	}
	car.charge.status = "Complete"
	car.observeCharge("charging_state", true, cfg, now)
	if car.unplugNotice(cfg, now.Add(time.Hour)) != nil {
		t.Fatal("retained completion")
	}
	car.observeCharge("charging_state", false, cfg, now)
	if car.unplugNotice(cfg, now) != nil || car.unplugNotice(cfg, now.Add(cfg.unplugDelay)) == nil || car.unplugNotice(cfg, now.Add(time.Hour)) != nil {
		t.Fatal("unplug delay or deduplication failed")
	}
	car.state = "online"
	car.observeCharge("state", false, cfg, now)
	car.battery = &base
	car.state = "charging"
	car.observeCharge("state", false, cfg, now)
	car.battery = &next
	if len(car.observeCharge("battery_level", false, cfg, now)) != 1 {
		t.Fatal("new session missed")
	}
}

func TestParkingContinuityAndSummary(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	now := time.Now().UTC()
	level := 78
	car := vehicle{id: 1, state: "online", battery: &level}
	old := drainWatches{restored: true, session: parkingSession{Start: now.Add(-time.Hour), ModeAt: now.Add(-time.Hour), On: true, Battery: &level}}
	old.sentry = sentryWatch{mode: true, modeKnown: true, parked: true, hasBaseline: true, floor: 78, baseline: 79, notifiedAt: 79, startedAt: now.Add(-time.Hour)}
	old.checkpoint(store, 1, now, true)
	for _, test := range []struct {
		after  time.Duration
		level  int
		resume bool
	}{{time.Minute, 78, true}, {time.Minute, 77, false}, {time.Hour, 78, false}} {
		w := drainWatches{sentry: old.sentry}
		w.sentry.floor, w.sentry.baseline = test.level, test.level
		w.resume(store, &car, now.Add(test.after))
		if (!w.session.Start.IsZero()) != test.resume {
			t.Fatalf("restored wrong session for %+v", test)
		}
		if !test.resume {
			continue
		}
		if w.sentry.baseline != 79 || w.session.Sentry != time.Hour {
			t.Fatal("lost previous observations")
		}
		end := 76
		next := vehicle{id: 1, state: "driving", battery: &end}
		cfg := config{parkingMinimum: time.Hour, reportZone: time.UTC, store: store, sentryCapacity: map[int]float64{1: 75}}
		item := w.observeParking(&next, "state", false, cfg, now.Add(2*time.Minute))
		if item == nil || item.kind != parkingSummary {
			t.Fatal("missing summary")
		}
		requireCardText(t, *item.custom, "哨兵开启", "1.50 kWh", "下降2%")
		old.checkpoint(store, 1, now, true)
	}
}

func TestDateCommandsAndSenderFilter(t *testing.T) {
	cfg := config{commandUsers: map[string]bool{"ou_1": true}, commandChats: map[string]bool{"oc_a": true}}
	var p larkim.P2MessageReceiveV1
	raw := `{"event":{"sender":{"sender_type":"user","sender_id":{"open_id":"ou_1"}},"message":{"message_id":"om_1","chat_id":"oc_a","chat_type":"group","message_type":"text","content":"{\"text\":\"@_bot 查行程 2026-12-01 第2页 #2\"}","mentions":[{"key":"@_bot","mentioned_type":"bot"}]}}}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	if cmd, ok := parseBotCommand(&p, cfg); !ok || cmd.date != "2026-12-01" || cmd.carID != 2 || cmd.page != 2 {
		t.Fatalf("%+v", cmd)
	}
	delete(cfg.commandUsers, "ou_1")
	cfg.commandUsers["ou_other"] = true
	if _, ok := parseBotCommand(&p, cfg); ok {
		t.Fatal("accepted unlisted sender")
	}
}

func TestAdminPasswordLength(t *testing.T) {
	for _, password := range []string{"123456789", "密码1234567"} {
		t.Setenv("ADMIN_PASSWORD", password)
		if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "ADMIN_PASSWORD must be at least 10 characters") {
			t.Fatalf("expected a length error for 9 characters, got %v", err)
		}
	}
	for _, password := range []string{"", "1234567890", "密码12345678", "1234567890abcdef"} {
		t.Setenv("ADMIN_PASSWORD", password)
		cfg, err := loadConfig()
		if err != nil || cfg.adminPassword != password {
			t.Fatalf("unexpected result for %d characters: %v", len([]rune(password)), err)
		}
	}
}

func TestDriveRecoveryAndIdle(t *testing.T) {
	start := time.Now().UTC()
	speed := 0.
	tr := trip{started: start, ended: start.Add(time.Minute), reading: tripPoint{Speed: &speed}}
	tr.location(coordinate{}, start)
	tr.power("6", 1, start)
	tr.location(coordinate{lon: .001}, start.Add(30*time.Second))
	tr.power("-3", 1, start.Add(30*time.Second))
	tr.location(coordinate{lon: .002}, tr.ended)
	route := tr.mapSnapshot()
	card := feishuCard{Elements: route.insightElements()}
	requireCardText(t, card, "占放电量 50.0%", "静止")
}
