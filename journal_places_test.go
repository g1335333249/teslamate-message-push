package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestJournalPlaceLookup(t *testing.T) {
	var calls atomic.Int32
	from := &gpsFix{point: coordinate{39.916527, 116.397128}}
	to := &gpsFix{point: coordinate{31.23, 121.47}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v3/geocode/regeo" || r.URL.Query().Get("location") != "116.403372,39.917931" {
			t.Error("lookup used the wrong endpoint or projection")
		}
		fmt.Fprint(w, `{"status":"1","regeocode":{"formatted_address":"北京市东城区景山前街4号"}}`)
	}))
	defer server.Close()
	prefs := defaults()
	c := config{prefs: &prefs, mapStyle: mapStyle{amap: &amapClient{baseURL: server.URL, key: "test"}}}
	var cache journalPlaces
	drives := []historicalDrive{
		{id: 1, carID: 1, route: tripMap{first: from, last: to}, destination: "家"},
		{id: 2, carID: 1, route: tripMap{last: from}},
	}
	prefs.Flags["privacy"] = true
	cache.resolve(t.Context(), c, drives)
	prefs.Flags["privacy"] = false
	prefs.Flags["maps"] = false
	cache.resolve(t.Context(), c, drives)
	if calls.Load() != 0 {
		t.Fatal("location sent while hidden")
	}
	prefs.Flags["maps"] = true
	cache.resolve(t.Context(), c, drives)
	const want = "北京市东城区景山前街4号"
	if calls.Load() != 1 || drives[0].origin != want || drives[0].destination != "家" || drives[1].origin != "" || drives[1].destination != want {
		t.Fatal("missing, duplicate or overwritten addresses", calls.Load(), drives)
	}
	samples := []driveSample{
		{historicalDrive: historicalDrive{id: 1, carID: 1}},
		{historicalDrive: historicalDrive{id: 2, carID: 1, destination: "公司"}},
		{historicalDrive: historicalDrive{id: 1, carID: 2}},
		{historicalDrive: historicalDrive{id: 1, carID: 1, start: time.Unix(100, 0)}},
	}
	cache.restore(samples)
	if samples[0].origin != want || samples[1].destination != "公司" || samples[2].origin != "" || samples[3].origin != "" {
		t.Fatal("cache ignored source, vehicle or timestamp")
	}
}

func TestJournalNoAddressOnLookupFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"0","infocode":"10001"}`)
	}))
	defer server.Close()
	c := config{mapStyle: mapStyle{amap: &amapClient{baseURL: server.URL, key: "test"}}}
	var cache journalPlaces
	drives := []historicalDrive{{origin: "公司", route: tripMap{last: &gpsFix{point: coordinate{31, 121}}}}}
	cache.resolve(t.Context(), c, drives)
	if len(cache.names) != 0 || drives[0].origin != "公司" || drives[0].destination != "" {
		t.Fatal("failed lookup should be retryable")
	}
}

func TestThinTraceKeepsCornerAndGap(t *testing.T) {
	trace := []tripPoint{
		{Point: [2]float64{30, 120}},
		{Point: [2]float64{30.001, 120}},
		{Point: [2]float64{30.002, 120}},
		{Point: [2]float64{30.003, 120}},
		{Point: [2]float64{30.003, 120.001}, Gap: true},
		{Point: [2]float64{30.003, 120.002}},
	}
	got := thinTrace(trace, 3)
	if len(got) != 3 || got[1].Point != trace[3].Point || !got[2].Gap || trace[5].Gap {
		t.Fatal(got)
	}
	for n := 2; n <= len(trace); n++ {
		got = thinTrace(trace, n)
		if len(got) != n || got[0].Point != trace[0].Point || got[n-1].Point != trace[5].Point {
			t.Fatal(n, got)
		}
	}
}
