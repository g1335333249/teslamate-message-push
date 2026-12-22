package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChargeStationIdentity(t *testing.T) {
	p := historicalDrive{origin: "示例充电站"}
	k := stationKey(p)
	if k == "" || k != stationKey(p) || strings.Contains(k, p.origin) {
		t.Fatal(k)
	}
	p.startAddress = sql.NullInt64{Int64: 42, Valid: true}
	if stationKey(p) != "a42" {
		t.Fatal("address identity lost")
	}
	p.startGeofence = sql.NullInt64{Int64: 8, Valid: true}
	if stationKey(p) != "f8" {
		t.Fatal("fence identity lost")
	}
	if stationKey(historicalDrive{}) != "" {
		t.Fatal("unknown places merged")
	}
}

func TestChargingAddressPermissionAndCache(t *testing.T) {
	c := testHub(t)
	c.hub = nil
	c.prefs.Flags["maps"] = true
	c.prefs.Flags["addressCache"] = true
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.URL.Query().Get("location") != "116.403372,39.917931" {
			t.Error("invalid projection")
		}
		fmt.Fprint(w, `{"status":"1","regeocode":{"formatted_address":"测试路 7 号"}}`)
	}))
	defer server.Close()
	c.mapStyle.amap = &amapClient{baseURL: server.URL, key: "test"}
	start := time.Unix(123456, 0)
	missing := historicalDrive{id: 9, carID: 1, start: start, route: tripMap{first: &gpsFix{point: coordinate{39.916527, 116.397128}}}}
	places := []historicalDrive{missing, missing, {origin: "家"}}
	places[1].id = 10
	c.prefs.Flags["chargePlaces"] = false
	resolveChargeNames(t.Context(), c, places)
	c.prefs.Flags["chargePlaces"] = true
	c.prefs.Flags["privacy"] = true
	resolveChargeNames(t.Context(), c, places)
	if count.Load() != 0 || places[0].origin != "" {
		t.Fatal("sent hidden location")
	}
	c.prefs.Flags["privacy"] = false
	resolveChargeNames(t.Context(), c, places)
	if count.Load() != 1 || places[0].origin != "测试路 7 号" || places[1].origin != places[0].origin || places[2].origin != "家" {
		t.Fatal("session name resolution")
	}
	c.store.chargingNames.names = nil
	places[0] = missing
	resolveChargeNames(t.Context(), c, places)
	if count.Load() != 1 || places[0].origin == "" {
		t.Fatal("persistent cache missed")
	}
	drives := []driveSample{{historicalDrive: missing}}
	restoreStops(c.store, drives, time.Now())
	if drives[0].origin != "" {
		t.Fatal("session address leaked into drive cache")
	}
}
