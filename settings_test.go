package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func testHub(t *testing.T) config {
	t.Helper()
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.store, err = openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cfg.store.db.Close() })
	cfg.outbox = newEventOutbox(cfg.store, "test")
	cfg.hub, err = newHub(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.current()
}

func TestLegacyImportAndOfflineBackup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("EVENTS", "not-an-event")
	t.Setenv("LOW_BATTERY_PERCENT", "invalid")
	var out bytes.Buffer
	old := `["EVENTS=drive_end,low_battery,charge_level,unplug_reminder","LOW_BATTERY_PERCENT=14","CHARGE_NOTIFY_LEVELS=75,95","CHARGE_UNPLUG_MINUTES=0","HEALTH_ALERT_AFTER_MINUTES=0","MQTT_PASSWORD=hidden-test-value","BATTERY_NEW_KWH=1:61"]`
	if e := prepareUpdate(strings.NewReader(old), &out); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(out.String(), "hidden-test-value") || !strings.Contains(out.String(), "imported=6") {
		t.Fatal(out.String())
	}
	backups, err := filepath.Glob(filepath.Join(dir, "backups", "*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatal(err, backups)
	}
	check := func(want int) {
		cfg, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		cfg.store, err = openUsageStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer cfg.store.db.Close()
		cfg.hub, err = newHub(cfg)
		if err != nil {
			t.Fatal(err)
		}
		cfg = cfg.current()
		if cfg.lowBatteryPct != want || cfg.eventEnabled(driveStart) || !cfg.eventEnabled(driveEnd) || !cfg.chargeLevels[75] || cfg.eventEnabled(unplugReminder) || cfg.healthDelay != 0 || cfg.newCapacity[1] != 61 {
			t.Fatal("incorrect migrated config")
		}
		if want == 14 {
			p := defaults()
			p.Revision = cfg.prefs.Revision
			raw, _ := json.Marshal(cfg.prefs)
			json.Unmarshal(raw, &p)
			p.Values["LOW_BATTERY_PERCENT"] = "29"
			if err := cfg.hub.save(p); err != nil {
				t.Fatal(err)
			}
			if cfg.current().lowBatteryPct != 29 || cfg.lowBatteryPct != 14 {
				t.Fatal("snapshot mutated")
			}
			if cfg.hub.save(p) == nil {
				t.Fatal("accepted a stale revision")
			}
		}
	}
	check(14)
	out.Reset()
	if e := prepareUpdate(strings.NewReader(old), &out); e != nil || !strings.Contains(out.String(), "imported=0") {
		t.Fatal(e, out.String())
	}
	check(29)
}

func TestAdminSettingsAccessAndValidation(t *testing.T) {
	t.Setenv("ADMIN_PASSWORD", "hidden-test-value")
	t.Setenv("CAR_IDS", "1")
	c := testHub(t)
	a := adminServer{cfg: c, sessions: map[string]time.Time{"ok": time.Now().Add(time.Minute)}}
	request := func(body any, authenticated bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, "https://local/admin/api/settings", bytes.NewReader(raw))
		r.Header.Set("X-TeslaMate", "admin")
		if authenticated {
			r.AddCookie(&http.Cookie{Name: adminCookie, Value: "ok"})
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "hidden-test-value") {
			t.Fatalf("unexpected response %d", w.Code)
		}
		return w
	}
	request(nil, false, 401)
	request(defaults(), false, 401)
	request(nil, true, 200)
	p := defaults()
	p.Flags[driveEnd] = false
	p.Flags["daily"] = false
	p.Flags["privacy"] = true
	request(p, true, 400)
	p.Values["privateZones"] = "31,120,200"
	p.Values["access"] = "ou_name=2"
	p.Flags["roles"] = true
	request(p, true, 400)
	p.Values["access"] = "ou_name=1"
	p.Values["LOW_BATTERY_PERCENT"] = "200"
	request(p, true, 400)
	if !c.current().eventEnabled(driveEnd) {
		t.Fatal("failed validation changed config")
	}
	p.Values["LOW_BATTERY_PERCENT"] = "12"
	request(p, true, 200)
	request(p, true, 400)
	if c.current().eventEnabled(driveEnd) || c.current().on("daily") || !c.current().mapStyle.private {
		t.Fatal("save not applied")
	}
	if _, ok := queryScope(c.current(), "ou_other"); ok {
		t.Fatal("unauthorized user")
	}
	if rows, e := extras[auditEntry](c.store, "audit/"); e != nil || len(rows) != 1 || rows[0].Source != "192.0.2.0/24" {
		t.Fatal(rows, e)
	}
}

func TestAdminControlCoverage(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range controls {
		if seen[f.Key] || f.Label == "" {
			t.Errorf("invalid control %s", f.Key)
		}
		seen[f.Key] = true
	}
	for key := range eventTitles {
		if !seen[key] {
			t.Fatal(key)
		}
	}
	for _, file := range []string{".env.example", "compose.yaml"} {
		raw, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		for key := range seen {
			if key == strings.ToUpper(key) && strings.Contains(string(raw), key) {
				t.Errorf("legacy variable %s in %s", key, file)
			}
		}
		if strings.Contains(string(raw), "EVENTS") {
			t.Fatal("EVENTS remains")
		}
	}
}

func TestNaturalDatesAndScopedButtons(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	for s, end := range map[string]string{"2026年12月1日到12月15日用车总结": "2026-12-15", "2026-12-01至2026-12-03总结": "2026-12-03"} {
		cmd, ok := naturalQuery(s, now)
		if !ok || cmd.date != "2026-12-01" || cmd.end != end {
			t.Fatal(cmd)
		}
	}
	cmd, ok := naturalQuery("最近30天哨兵耗了多少电？", now)
	if !ok || cmd.date != "2026-11-17" {
		t.Fatal(cmd)
	}
	c := testHub(t)
	p := defaults()
	p.Flags["quick"] = true
	p.Flags["roles"] = true
	p.Flags["split"] = true
	p.Values["access"] = "ou_me=1,2"
	p.Values["routes"] = "1/drive_end=oc_team\n*/drive_end=oc_team"
	c.prefs = &p
	c.commandChats = map[string]bool{"oc_team": true}
	if targets := c.targets(1, driveEnd); len(targets) != 1 || len(c.targets(1, driveStart)) != 0 {
		t.Fatal(targets)
	}
	e := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "ou_me"}, Action: &callback.CallBackAction{Value: map[string]any{"query": "今日总结"}}, Context: &callback.Context{OpenMessageID: "om_abc", OpenChatID: "oc_team"}}}
	cmd, ok = quickAction(c, e)
	if !ok || cmd.user != "ou_me" {
		t.Fatal(cmd)
	}
	e.Event.Operator.OpenID = "ou_else"
	if _, ok = quickAction(c, e); ok {
		t.Fatal("unauthorized button")
	}
}

func TestMaskedRoutesLedgerAndMaintenance(t *testing.T) {
	c := testHub(t)
	samples := []tripPoint{{Point: [2]float64{31, 120}}, {Point: [2]float64{31, 121}}, {Point: [2]float64{31, 122}}}
	pts := clipSamples(samples, []privacyZone{{coordinate{31, 121}, 100}})
	if len(pts) != 2 || !pts[1].Gap || len(trackLines(pts)) != 2 || samples[2].Gap {
		t.Fatal("privacy gap")
	}
	for _, format := range []string{"kml", "gpx", "geojson"} {
		w := httptest.NewRecorder()
		exportTrack(w, format, atlasTrip{ID: 1, Points: samples})
		if !strings.Contains(w.Body.String(), "121") {
			t.Fatal(format)
		}
	}
	now := time.Now().In(c.reportZone)
	past := now.AddDate(-1, 0, 0)
	if e := putExtra(c.store, "audit/old", auditEntry{At: past}); e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"Category":"停车","Amount":12.20,"Day":"%s"}`, now.Format(time.DateOnly))))
	if e := editExpense(t.Context(), nil, c, 1, r); e != nil {
		t.Fatal(e)
	}
	if e := cleanHistory(c, now); e != nil {
		t.Fatal(e)
	}
	if list, e := extras[auditEntry](c.store, "audit/"); e != nil || len(list) != 0 {
		t.Fatal(e)
	}
	w := commandWindow("本月总结", now)
	f, e := getFinance(t.Context(), nil, c, 1, w)
	if e != nil || f.Total != 12.2 {
		t.Fatal(f, e)
	}
	if other, e := getFinance(t.Context(), nil, c, 2, w); e != nil || other.Total != 0 {
		t.Fatal("ledger crossed vehicles")
	}
	w = latestReport(monthly, now)
	data, e := posterPNG(w, []vehicleUsage{{id: 1, drives: 1, distanceKM: 23}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := png.Decode(bytes.NewReader(data)); e != nil {
		t.Fatal(e)
	}
}

func TestAlertDedupAndObservedKeys(t *testing.T) {
	c := testHub(t)
	p := defaults()
	p.Flags["rapidDrop"] = true
	c.prefs = &p
	var watch localWatch
	now := time.Now()
	level := 80
	v := vehicleSnapshot{id: 1, state: "online", battery: &level}
	watch.check(t.Context(), nil, c, v, now)
	level = 74
	for _, minutes := range []int{60, 61} {
		watch.check(t.Context(), nil, c, v, now.Add(time.Duration(minutes)*time.Minute))
	}
	key, n, e := c.outbox.next(now.Add(2 * time.Hour))
	if e != nil || n.Kind != "rapidDrop" || n.Card == nil {
		t.Fatal(n.Kind, e)
	}
	if e = c.outbox.finish(key, n, false, nil, now); e != nil {
		t.Fatal(e)
	}
	if k, _, _ := c.outbox.next(now.Add(2 * time.Hour)); k != nil {
		t.Fatal("duplicate alert")
	}
	if e = c.outbox.enqueue(event{kind: driveEnd, observedAt: now, carID: 1, zone: time.UTC}); e != nil {
		t.Fatal(e)
	}
	if ok, e := c.outbox.alreadyQueued(1, driveEnd, now.Add(-time.Second)); e != nil || !ok {
		t.Fatal("missing marker")
	}
	if ok, _ := c.outbox.alreadyQueued(2, driveEnd, now); ok {
		t.Fatal("marker crossed vehicles")
	}
}

func TestGroupRetryDoesNotResendPrimary(t *testing.T) {
	c := testHub(t)
	p := defaults()
	p.Flags["split"] = true
	p.Values["routes"] = "1/low_battery=oc_secondary"
	c.prefs = &p
	c.commandChats = map[string]bool{"oc_secondary": true}
	var primary, secondary atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/webhook":
			primary.Add(1)
		case "/open-apis/im/v1/messages":
			if secondary.Add(1) == 1 {
				fmt.Fprint(w, `{"code":1}`)
				return
			}
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
			return
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer srv.Close()
	f := newFeishu(srv.URL+"/webhook", "")
	f.images = &feishuImages{client: srv.Client(), baseURL: srv.URL}
	now := time.Now()
	card := newTeslaMateCard("测试", "blue")
	q := c.outbox
	if err := q.enqueue(event{kind: lowBattery, carID: 1, observedAt: now, custom: &card}); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		key, n, e := q.next(now.Add(time.Hour))
		if e != nil || key == nil {
			t.Fatal(e)
		}
		digest, err := q.deliver(t.Context(), key, &n, c, nil, f)
		if (attempt == 0) != (err != nil) {
			t.Fatalf("attempt %d %v", attempt, err)
		}
		if e = q.finish(key, n, digest, err, now); e != nil {
			t.Fatal(e)
		}
	}
	if primary.Load() != 1 || secondary.Load() != 2 {
		t.Fatal(primary.Load(), secondary.Load())
	}
}
