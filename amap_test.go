package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestShortTripsFitViewportAndClampedTileZoom(t *testing.T) {
	now := time.Unix(1000, 0)
	start := &gpsFix{point: coordinate{lat: 31.22, lon: 121.46}, at: now}
	build := func(lonDelta float64) tripMap {
		end := &gpsFix{point: coordinate{lat: start.point.lat, lon: start.point.lon + lonDelta}, at: now.Add(time.Minute)}
		return tripMap{started: now, ended: end.at, first: start, last: end}
	}
	short, long := build(0.001), build(0.2)
	shortView := viewport(short, mercator, 21)
	longView := viewport(long, mercator, 21)
	if shortView.zoom <= 17 || shortView.world <= longView.world {
		t.Fatalf("short trip not zoomed in: short %d long %d", shortView.zoom, longView.zoom)
	}
	for _, fixture := range []struct {
		route tripMap
		view  mapViewport
	}{{short, shortView}, {long, longView}} {
		width := fixture.view.pixel(fixture.route.last.point).X - fixture.view.pixel(fixture.route.first.point).X
		if width < 800 || width > 830 {
			t.Fatalf("trip only uses %d pixels of a %d pixel map", width, mapWidth)
		}
	}

	var high, legacy atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{zoom}/{x}/{y}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("zoom") != "16" {
			high.Add(1)
			http.NotFound(w, r)
			return
		}
		legacy.Add(1)
		png.Encode(w, image.NewRGBA(image.Rect(0, 0, tileSize, tileSize)))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	style := mapStyle{tileURL: server.URL + "/{z}/{x}/{y}", attribution: "Test roads", tileMaxZoom: 19}
	if _, source, err := renderRoute(t.Context(), short, nil, nil, style); err != nil || source != style.attribution || high.Load() == 0 || legacy.Load() == 0 {
		t.Fatalf("legacy tile source failed: %q, error %v, requests %d/%d", source, err, high.Load(), legacy.Load())
	}
}

func TestAmapProvidesRoadsAndFillsOnlyMissingPlaceNames(t *testing.T) {
	now := time.Unix(1000, 0)
	first := &gpsFix{point: coordinate{lat: 31.226, lon: 121.468}, at: now}
	last := &gpsFix{point: coordinate{lat: 31.226, lon: 121.469}, at: now.Add(time.Minute)}
	leg := tripLeg{from: *first, to: *last, km: 0.095, wh: 20, measuredSeconds: 60}
	route := tripMap{started: now, ended: last.at, first: first, last: last, legs: []tripLeg{leg}}
	view := viewport(route, amapProjection, 20)
	road := color.RGBA{218, 221, 227, 255}
	credit := color.RGBA{70, 90, 190, 255}
	var lookups atomic.Int32
	mapRequested := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v3/geocode/regeo", func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		q := r.URL.Query()
		if q.Get("location") != mapLocation(gcj02(last.point)) || q.Get("location") == mapLocation(last.point) || q.Get("key") != "test-key" {
			t.Errorf("geocoder received wrong coordinates or key: %v", q)
		}
		select {
		case <-mapRequested:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, `{"status":"1","infocode":"10000","regeocode":{"formatted_address":"上海市黄浦区测试路18号"}}`)
	})
	mux.HandleFunc("GET /v3/staticmap", func(w http.ResponseWriter, r *http.Request) {
		close(mapRequested)
		q := r.URL.Query()
		if q.Get("location") != mapLocation(view.center()) || q.Get("zoom") != "17" || q.Get("scale") != "1" || q.Get("key") != "test-key" {
			t.Errorf("road map received wrong center, zoom, or key: %v", q)
		}
		var width, height int
		if _, err := fmt.Sscanf(q.Get("size"), "%d*%d", &width, &height); err != nil || width < 1 || width >= mapWidth || height < 1 || height >= mapHeight {
			t.Errorf("unexpected short trip source size: %q", q.Get("size"))
			http.Error(w, "invalid size", http.StatusBadRequest)
			return
		}
		base := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.Draw(base, base.Bounds(), image.NewUniform(road), image.Point{}, draw.Src)
		draw.Draw(base, image.Rect(0, height-4, 4, height), image.NewUniform(credit), image.Point{}, draw.Src)
		png.Encode(w, base)
	})
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"code":0,"tenant_access_token":"test-token","expire":7200}`)
	})
	mux.HandleFunc("POST /open-apis/im/v1/images", func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("image")
		if err != nil {
			t.Errorf("could not read uploaded map: %v", err)
			http.Error(w, "no image", http.StatusBadRequest)
			return
		}
		defer f.Close()
		img, err := png.Decode(f)
		if err != nil {
			t.Errorf("invalid route image: %v", err)
			return
		}
		if img.At(mapWidth/2, 100) != road || img.At(12, mapHeight-12) != credit {
			t.Error("road background or provider attribution missing")
		}
		p := view.pixel(first.point).Add(image.Pt(10, 0))
		if img.At(p.X, p.Y) != mapBlue {
			t.Errorf("start marker not aligned to GCJ-02 basemap: %v", p)
		}
		fmt.Fprint(w, `{"code":0,"data":{"image_key":"img_amap"}}`)
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	amap := &amapClient{baseURL: server.URL, key: "test-key"}
	app := &feishuImages{baseURL: server.URL, id: "test-app", secret: "test", client: server.Client()}
	style := mapStyle{amap: amap, lowWhKM: 150, highWhKM: 220}
	drive := historicalDrive{id: 5, origin: "家", route: route}
	elements := historicalRouteElements(t.Context(), drive, style, app)
	if lookups.Load() != 1 || elements[0].Text.Content != "A 起点 · 家\nB 终点 · 上海市黄浦区测试路18号" {
		t.Fatalf("wrong place names or redundant lookup: %s", elements[0].Text.Content)
	}
	body, _ := json.Marshal(elements)
	if !strings.Contains(string(body), "img_amap") || !strings.Contains(string(body), "高德地图") || strings.Contains(string(body), "test-key") {
		t.Fatalf("wrong map card: %s", body)
	}
	actions := elements[len(elements)-1].Actions
	if len(actions) != 2 {
		t.Fatalf("missing map links: %+v", elements)
	}
	link, err := url.Parse(actions[1].URL)
	if err != nil || link.Host != "uri.amap.com" || link.Query().Get("coordinate") != "wgs84" || link.Query().Get("position") != mapLocation(last.point) {
		t.Fatalf("wrong Amap link: %s", actions[1].URL)
	}
	if names := tripPlaceNames(t.Context(), nil, first, last, "", ""); names != [2]string{"暂无地点名称", "暂无地点名称"} {
		t.Fatalf("coords leaked into the place labels: %v", names)
	}
}

func TestAmapRetriesTransientAddressRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			// Close the first connection without headers, as a brief network interruption would.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			return
		}
		fmt.Fprint(w, `{"status":"1","regeocode":{"formatted_address":"测试路18号"}}`)
	}))
	defer server.Close()
	amap := &amapClient{baseURL: server.URL, key: "test-secret"}
	address, err := amap.address(t.Context(), coordinate{lat: 31.226, lon: 121.468})
	if err != nil || address != "测试路18号" || requests.Load() != 2 {
		t.Fatalf("address retry failed: address=%q error=%v requests=%d", address, err, requests.Load())
	}
}

func TestAmapDoesNotRetryKeyRejection(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"status":"0","infocode":"10001"}`)
	}))
	defer server.Close()
	amap := &amapClient{baseURL: server.URL, key: "test-secret"}
	_, err := amap.address(t.Context(), coordinate{lat: 31.226, lon: 121.468})
	if err == nil || err.Error() != "Amap returned API code 10001" || requests.Load() != 1 {
		t.Fatalf("unexpected API rejection: %v, requests=%d", err, requests.Load())
	}
}

func TestAmapTransportErrorsKeepLocationAndKeyPrivate(t *testing.T) {
	for _, tc := range []struct {
		err   error
		want  string
		retry bool
	}{
		{context.DeadlineExceeded, "Amap request timed out", true},
		{io.EOF, "Amap connection closed before the response completed", true},
		{&net.DNSError{Name: "sensitive-resolver-name", IsNotFound: true}, "Amap DNS lookup failed", false},
		{&tls.CertificateVerificationError{Err: fmt.Errorf("private certificate detail")}, "Amap TLS certificate validation failed", false},
	} {
		wrapped := &url.Error{Op: "Get", URL: "https://example.invalid/?key=test-secret&location=121.468,31.226", Err: tc.err}
		retry, err := amapTransportError(wrapped)
		if retry != tc.retry || err.Error() != tc.want {
			t.Errorf("wrong error category: retry=%t error=%v", retry, err)
		}
	}
}
