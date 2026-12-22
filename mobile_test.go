package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"math/big"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMobileTireIdentityAndFreshness(t *testing.T) {
	at := time.UnixMilli(1760000000123)
	var v vehicleSnapshot
	v.tires.apply("tpms_pressure_fl", "2.64", true, at)
	v.tires.apply("tpms_pressure_fr", "2.71", false, at)
	v.tires.apply("tpms_soft_warning_rl", "true", false, at)
	v.tires.apply("tpms_pressure_rr", "2.88", false, at.Add(-time.Minute))
	p := defaults()
	m := mobileSnapshot(config{prefs: &p, reportZone: time.UTC}, v, at)
	times := m["tireTimes"].([4]*int64)
	if times[0] != nil || *times[1] != at.UnixMilli() || times[2] != nil || *times[3] != at.Add(-time.Minute).UnixMilli() {
		t.Fatal("per-wheel timestamps lost or retained data marked fresh")
	}
	if m["tireWarnings"].([4]bool) != [4]bool{false, false, true, false} {
		t.Fatal("warning assigned to wrong tire")
	}
}

func TestInstrumentPowerIndependentOfMapSimplification(t *testing.T) {
	p := defaults()
	p.Flags["maps"] = true
	p.Flags["privacy"] = false
	now := time.UnixMilli(1760000000123)
	points := make([]tripPoint, 1001)
	for i := range points {
		kw := float64(i) - 990
		points[i] = tripPoint{At: now.Add(time.Duration(i-1000) * time.Second).UnixMilli(), Power: &kw}
	}
	points[995].Gap = true
	points[997].Power = nil
	v := vehicleSnapshot{state: "driving", route: &tripMap{series: points}}
	c := config{prefs: &p, reportZone: time.UTC}
	m := mobileSnapshot(c, v, now)
	history := m["powerHistory"].([]mobilePowerSample)
	if len(history) != 61 || *history[0].KW != -50 || !history[55].Gap || history[57].KW != nil || *history[60].KW != 10 {
		t.Fatal("expected one minute of signed samples with gaps")
	}
	p.Flags["maps"] = false
	if _, ok := mobileSnapshot(c, v, now)["powerHistory"]; ok {
		t.Fatal("unexpected route data")
	}
}

func TestMobilePrivacyAndSampling(t *testing.T) {
	p := defaults()
	p.Flags["privacy"] = true
	c := config{prefs: &p, reportZone: time.UTC}
	v := vehicleSnapshot{state: "driving", route: &tripMap{started: time.Now(), series: []tripPoint{{Point: [2]float64{1, 2}}}}, fix: &coordinate{1, 2}, nav: &activeNavigation{name: "secret"}, fence: "secret"}
	for _, key := range []string{"path", "powerHistory", "fix", "place", "destination"} {
		if _, ok := mobileSnapshot(c, v, time.Now())[key]; ok {
			t.Fatal(key)
		}
	}
	p.Flags["privacy"] = false
	p.Flags["maps"] = true
	if mobileSnapshot(c, v, time.Now())["place"] != "secret" {
		t.Fatal("missing unmasked location")
	}
	points := make([]tripPoint, 1250)
	for i := range points {
		points[i].At = int64(i)
	}
	points[240].Gap = true
	for _, limit := range []int{2, 3, 65, 140, 3500} {
		samples := thinTrace(points, limit)
		if len(samples) > limit || samples[0].At != 0 || samples[len(samples)-1].At != 1249 {
			t.Fatal(limit)
		}
		for _, s := range samples {
			if s.At >= 240 {
				if !s.Gap {
					t.Fatal("bridged masked segment", limit)
				}
				break
			}
		}
	}
}

func TestRuleBoundariesAndIdempotency(t *testing.T) {
	c := testHub(t)
	const key = "rule/1/abc"
	rule := expense{ID: "abc", Day: "2024-01-31", Car: 1, Category: "停车", Amount: 150, Interval: 1, Session: 31}
	if err := putExtra(c.store, key, rule); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2024, 3, 31, 0, 0, 0, 0, c.reportZone)
	for range 2 {
		if err := postDue(c, 1, now); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := extras[expense](c.store, "expense/1/")
	if err != nil || len(entries) != 3 || entries[1].Day != "2024-02-29" || entries[2].Day != "2024-03-31" || entries[2].Session != 0 {
		t.Fatal(entries, err)
	}
	next, err := extras[expense](c.store, "rule/1/")
	if err != nil || len(next) != 1 || next[0].Day != "2024-04-30" {
		t.Fatal(next, err)
	}
	if got := nextDue(now.AddDate(0, 0, -31), 12, 29).Format(time.DateOnly); got != "2025-02-28" {
		t.Fatal(got)
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"Category":"停止周期","ID":"abc"}`))
	if err := editExpense(t.Context(), nil, c, 1, req); err != nil {
		t.Fatal(err)
	}
	if err := postDue(c, 1, now.AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	entries, _ = extras[expense](c.store, "expense/1/")
	if len(entries) != 3 {
		t.Fatal(entries)
	}
}

func TestAppleSignatureAndAccess(t *testing.T) {
	c := testHub(t)
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"ID":"68681883-a01b-4c54-a263-9d852edbf249","Enable":true,"Car":1}`))
	w := httptest.NewRecorder()
	appleRegister(w, r, c)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	a, err := appleSign(appleCredentials{KeyID: "test", Team: "test"}, der, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(a.token, ".")
	h := sha256.Sum256([]byte(strings.Join(parts[:2], ".")))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 || !ecdsa.Verify(&key.PublicKey, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("ES256 verification failed")
	}
}
