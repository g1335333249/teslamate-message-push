package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInteractiveTripCardAndPersistentMap(t *testing.T) {
	dir := t.TempDir()
	store, err := openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pages := &tripMapPages{zone: time.UTC, store: store}
	mux := http.NewServeMux()
	pages.register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	pages.publicURL = server.URL

	style := mapStyle{pages: pages, lowWhKM: 150, highWhKM: 220}
	now := time.Now()
	item := sampleTripEvent(now, style)
	elements := historicalRouteElements(t.Context(), historicalDrive{origin: "家", destination: "公司", route: *item.route}, style, nil)
	button := elements[len(elements)-1].Actions[0]
	if button.Type != "primary" || button.Text.Content != "打开交互地图" {
		t.Fatalf("historical card missing interactive map: %+v", button)
	}

	liveReply := make(chan string, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message feishuMessage
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil || message.Card == nil {
			t.Errorf("bad live card: %v, %+v", err, message)
			fmt.Fprint(w, `{"code":0}`)
			return
		}
		last := message.Card.Elements[len(message.Card.Elements)-1]
		liveReply <- last.Actions[0].URL
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer hook.Close()
	if err := newFeishu(hook.URL, "").sendTrip(t.Context(), item, style, false); err != nil {
		t.Fatal(err)
	}
	if live := <-liveReply; !strings.HasPrefix(live, server.URL+"/trip-maps/") || live == button.URL {
		t.Fatalf("live card missing independent interactive map: %q", live)
	}

	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	pages.store = store

	read := func(path string, code int) (*http.Response, string) {
		t.Helper()
		resp, err := server.Client().Get(path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != code {
			t.Fatalf("GET returned %d, want %d: %s (%v)", resp.StatusCode, code, raw, err)
		}
		return resp, string(raw)
	}

	page, html := read(button.URL, http.StatusOK)
	if !strings.Contains(html, "行程地图") || page.Header.Get("Cache-Control") != "private, no-store" || page.Header.Get("Referrer-Policy") != "origin" {
		t.Fatalf("map page lacks privacy headers or content: %+v %q", page.Header, html)
	}
	for _, asset := range []string{"trip.css", "trip.js"} {
		if !strings.Contains(html, asset+"?v="+tripMapAssetVersion) {
			t.Fatalf("map page did not version %s", asset)
		}
	}
	_, raw := read(button.URL+"data.json", http.StatusOK)
	for _, want := range []string{`"name":"家"`, `"name":"公司"`, `"label":"250–300"`, `"label":"100–150"`, osmTiles} {
		if !strings.Contains(raw, want) {
			t.Errorf("map data missing %q: %s", want, raw)
		}
	}
	read(server.URL+"/trip-maps/invalid/data.json", http.StatusNotFound)
	read(server.URL+"/trip-maps/assets/leaflet.js", http.StatusOK)
}

func TestSavedTripUsesBasemapFromCurrentConfiguration(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	pages := &tripMapPages{publicURL: "https://maps.example.test", zone: time.UTC, store: store}
	now := time.Now()
	origin := gpsFix{coordinate{31.22, 121.47}, now.Add(-time.Minute)}
	end := gpsFix{coordinate{31.221, 121.472}, now}
	route := &tripMap{started: origin.at, ended: end.at, first: &origin, last: &end}
	link, ok := pages.button(route, nil, nil, [2]string{"起点地址", "终点地址"}, mapStyle{})
	if !ok {
		t.Fatal("failed to save a route before enabling AMap")
	}
	read := func(pages *tripMapPages, query string) string {
		t.Helper()
		mux := http.NewServeMux()
		pages.register(mux)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, link.URL+"data.json"+query, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("old link did not work: %d %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	if body := read(pages, ""); !strings.Contains(body, `"amapStatus":"not_configured"`) || strings.Contains(body, "amapScript") {
		t.Fatalf("missing AMap configuration state: %s", body)
	}
	configured := &tripMapPages{
		publicURL: pages.publicURL, zone: pages.zone, store: store,
		amap: &browserAMap{key: "browser-key", securityCode: "private-security-code"},
	}
	mux := http.NewServeMux()
	configured.register(mux)
	page := httptest.NewRecorder()
	mux.ServeHTTP(page, httptest.NewRequest(http.MethodGet, link.URL, nil))
	policy := page.Header().Get("Content-Security-Policy")
	if page.Code != http.StatusOK || !strings.Contains(policy, "script-src 'self' https://webapi.amap.com https://jsapi-service.amap.com ") {
		t.Fatalf("map page must allow the AMap SDK redirect and module host: %d %s", page.Code, policy)
	}
	body := read(configured, "?map=amap")
	var view struct {
		Route      browserTrip
		AMapScript string
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil || view.AMapScript == "" || view.Route.From == nil ||
		view.Route.From.Point != browserPoint(gcj02(origin.point)) || view.Route.From.Name != "起点地址" {
		t.Fatalf("old route did not load the newly configured AMap basemap: %s (%v)", body, err)
	}
}

func TestInteractiveMapLinkExpiryAndTileValidation(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("key") != "example-tile-key" || r.URL.Path != "/2/1/1.png" {
			t.Errorf("unexpected tile request: %v", r.URL)
		}
		png.Encode(w, image.NewRGBA(image.Rect(0, 0, tileSize, tileSize)))
	}))
	defer upstream.Close()
	pages := &tripMapPages{zone: time.UTC, store: store, tileURL: upstream.URL + "/{z}/{x}/{y}.png?key=example-tile-key", tileMaxZoom: 16, tileAttribution: "Mock roads"}
	mux := http.NewServeMux()
	pages.register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	pages.publicURL = server.URL

	expired := fmt.Sprintf("%016x-ABCDEFGHIJKLMNOPQRSTUVXYZ234", time.Now().Add(-time.Hour).Unix())
	if err := store.saveTripMap(time.Now(), expired, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	status := func(path string, code int) {
		t.Helper()
		resp, err := server.Client().Get(path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != code {
			t.Fatalf("GET returned %d, want %d", resp.StatusCode, code)
		}
	}
	status(server.URL+"/trip-maps/"+expired+"/data.json", http.StatusNotFound)

	style := mapStyle{pages: pages, lowWhKM: 150, highWhKM: 220}
	route := sampleTripEvent(time.Now(), style).route
	link, ok := pages.button(route, nil, nil, [2]string{}, style)
	if !ok {
		t.Fatal("test map was not created")
	}
	resp, err := server.Client().Get(link.URL + "data.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || strings.Contains(string(raw), "example-tile-key") || !strings.Contains(string(raw), `"./tiles/{z}/{x}/{y}"`) {
		t.Fatalf("invalid custom tile descriptor: %s (%v)", raw, err)
	}
	status(link.URL+"tiles/2/1/1", http.StatusOK)
	status(link.URL+"tiles/2/4/1", http.StatusNotFound)
	status(server.URL+"/trip-maps/"+expired+"/tiles/2/1/1", http.StatusNotFound)
	if calls.Load() != 1 {
		t.Fatalf("expected one upstream tile, got %d", calls.Load())
	}
}

func TestTripStartLinkTracksOnlyItsTripAndKeepsFinalRoute(t *testing.T) {
	dir := t.TempDir()
	store, err := openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pages := &tripMapPages{publicURL: "https://maps.example.test", zone: time.UTC, store: store}
	style := mapStyle{pages: pages, lowWhKM: 150, highWhKM: 220}
	tracker := tracker{cars: make(map[int]*vehicle), trackTrips: true, trackLive: true}
	at := time.Now().UTC().Truncate(time.Second)
	tracker.apply(1, "state", "online", true, at)
	tracker.apply(1, "state", "driving", false, at)
	items := tracker.cars[1].notices(at.Add(driveGrace))
	if len(items) != 1 || items[0].kind != driveStart || items[0].route == nil {
		t.Fatalf("missing start notice: %+v", items)
	}
	links := make(chan string, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg feishuMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || msg.Card == nil {
			t.Errorf("missing Feishu card: %v", err)
		} else {
			for _, element := range msg.Card.Elements {
				for _, action := range element.Actions {
					if action.Text.Content == "打开交互地图" {
						links <- action.URL
					}
				}
			}
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer hook.Close()
	if err := newFeishu(hook.URL, "").sendEvent(t.Context(), items[0], style); err != nil {
		t.Fatal(err)
	}
	var link string
	select {
	case link = <-links:
	default:
		t.Fatal("missing interactive map button before the first GPS sample")
	}

	mux := http.NewServeMux()
	pages.register(mux)
	readStream := func(params string) browserTrip {
		t.Helper()
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, link+"data.json"+params, nil))
		var view struct{ Route browserTrip }
		if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || response.Code != http.StatusOK {
			t.Fatalf("failed to load route: %d %s (%v)", response.Code, response.Body, err)
		}
		return view.Route
	}
	read := func() browserTrip { return readStream("") }
	if waiting := read(); waiting.State != "driving" || waiting.From != nil || waiting.Current != nil {
		t.Fatalf("map invented a location before the first report: %+v", waiting)
	}
	locate := func(id int, seconds int, longitude float64) {
		tracker.apply(id, "location", fmt.Sprintf(`{"latitude":31.22,"longitude":%.6f}`, longitude), false, at.Add(time.Duration(seconds)*time.Second))
	}
	locate(1, 3, 121.470)
	locate(1, 15, 121.471)
	locate(2, 16, 121.600)
	current := read()
	if current.From == nil || current.From.Point != ([2]float64{31.22, 121.470}) ||
		current.Current == nil || current.Current.Point != ([2]float64{31.22, 121.471}) ||
		current.To != nil || current.FixAt == nil || !current.FixAt.Equal(at.Add(15*time.Second)) || len(current.Segments) == 0 {
		t.Fatalf("wrong live trajectory: %+v", current)
	}
	delta := readStream(fmt.Sprintf("?stream=1&count=1&last=%d", at.Add(3*time.Second).UnixMilli()))
	if delta.Offset != 1 || len(delta.Samples) != 1 || len(delta.Segments) != 0 || delta.Samples[0].Point != current.Current.Point {
		t.Fatalf("invalid map delta %+v", delta)
	}
	if reset := readStream("?stream=1&count=1&last=1"); reset.Offset != 0 || len(reset.Samples) != 2 {
		t.Fatal("stale cursor must reset")
	}
	locate(1, 130, 121.474) // The latest marker advances across a gap without drawing a false segment.
	gap := read()
	if gap.Current == nil || gap.Current.Point[1] != 121.474 || len(gap.Segments) == 0 {
		t.Fatalf("map lost the latest position or prior route: %+v", gap)
	}
	points := gap.Segments[len(gap.Segments)-1].Points
	if points[len(points)-1][1] != 121.471 {
		t.Fatalf("map filled a gap in the GPS data: %+v", gap)
	}
	tracker.apply(1, "state", "online", false, at.Add(142*time.Second))
	locate(1, 143, 121.475)
	ended := tracker.cars[1].notices(at.Add(142*time.Second + driveGrace))
	if len(ended) != 1 || ended[0].kind != driveEnd {
		t.Fatalf("missing completed trip event: %+v", ended)
	}
	if err := newFeishu(hook.URL, "").sendEvent(t.Context(), ended[0], style); err != nil {
		t.Fatal(err)
	}
	select {
	case endLink := <-links:
		if endLink != link {
			t.Fatalf("start and end cards point to different maps")
		}
	default:
		t.Fatal("missing interactive map in the end card")
	}
	tracker.apply(1, "state", "driving", false, at.Add(160*time.Second))
	locate(1, 175, 121.476)
	final := read()
	if final.State != "ended" || final.Current != nil || final.To == nil || final.To.Point[1] != 121.475 || final.Ended == "" {
		t.Fatalf("start link did not finish at the correct point: %+v", final)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openUsageStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	pages.store = store
	if saved := read(); saved.State != "ended" || saved.To == nil || saved.To.Point != final.To.Point {
		t.Fatalf("final route lost after reopening store: %+v", saved)
	}
}

func TestAMapInteractiveCoordinatesAndScopedProxy(t *testing.T) {
	store, err := openUsageStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	pages := &tripMapPages{
		publicURL: "https://maps.example.test", zone: time.UTC, store: store,
		amap: &browserAMap{key: "browser-key", securityCode: "private-security-code"},
	}
	style := mapStyle{pages: pages, lowWhKM: 150, highWhKM: 220}
	now := time.Now()
	origin := gpsFix{coordinate{31.22, 121.47}, now.Add(-time.Minute)}
	latest := gpsFix{coordinate{31.221, 121.472}, now}
	link, ok := pages.button(&tripMap{live: &liveTripMap{
		route: tripMap{started: origin.at, first: &origin, last: &latest, legs: []tripLeg{{from: origin, to: latest}}},
		fix:   &latest,
	}}, nil, nil, [2]string{}, style)
	if !ok {
		t.Fatal("no live map link")
	}
	mux := http.NewServeMux()
	pages.register(mux)
	read := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, link.URL+path, nil))
		if w.Code != status || strings.Contains(w.Body.String(), pages.amap.securityCode) {
			t.Fatalf("unexpected response for %q: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, provider := range []string{"", "?map=amap"} {
		var view struct {
			Route      browserTrip
			AMapScript string
		}
		if err := json.Unmarshal([]byte(read("data.json"+provider, http.StatusOK)), &view); err != nil {
			t.Fatal(err)
		}
		point := latest.point
		if provider != "" {
			point = gcj02(point)
		}
		if view.Route.Current == nil || view.Route.Current.Point != browserPoint(point) || !strings.Contains(view.AMapScript, "key=browser-key") {
			t.Fatalf("wrong position or script for provider %q: %+v", provider, view)
		}
	}
	read("_AMapService/v4/map/styles?callback=alert%281%29", http.StatusBadRequest)
	read("_AMapService/v3/direction/driving", http.StatusNotFound)
	client := amapHTTPClient
	t.Cleanup(func() { amapHTTPClient = client })
	amapHTTPClient = &http.Client{Transport: amapTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "webapi.amap.com" || r.URL.Path != "/v4/map/styles" ||
			r.URL.Query().Get("key") != pages.amap.key || r.URL.Query().Get("jscode") != pages.amap.securityCode ||
			r.Header.Get("Referer") != pages.publicURL+"/" {
			t.Fatalf("AMap credentials or origin weren't forwarded to the expected host: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"style":[]}`))}, nil
	})}
	read("_AMapService/v4/map/styles?key=another-key&jscode=another-code", http.StatusOK)
}

type amapTestTransport func(*http.Request) (*http.Response, error)

func (r amapTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return r(req)
}
