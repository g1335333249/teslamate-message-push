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
	_, raw := read(button.URL+"data.json", http.StatusOK)
	for _, want := range []string{`"name":"家"`, `"name":"公司"`, `"band":3`, `"band":1`, osmTiles} {
		if !strings.Contains(raw, want) {
			t.Errorf("map data missing %q: %s", want, raw)
		}
	}
	read(server.URL+"/trip-maps/invalid/data.json", http.StatusNotFound)
	read(server.URL+"/trip-maps/assets/leaflet.js", http.StatusOK)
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
	link, ok := pages.button(route, nil, [2]string{}, style)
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
