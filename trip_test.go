package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestTripCapture(t *testing.T) {
	start := time.Unix(1000, 0)
	tracker := tracker{cars: make(map[int]*vehicle), threshold: 20, trackTrips: true, powerScale: 1}
	step := func(at time.Duration, field, value string, retained bool) []event {
		return tracker.apply(1, field, value, retained, start.Add(at))
	}
	step(-time.Second, "state", "online", true)
	step(-time.Second, "location", `{"latitude":0,"longitude":0}`, true)
	step(-time.Second, "power", "36", false)
	if got := step(0, "state", "driving", false); len(got) != 0 {
		t.Fatalf("start notice bypassed GPS grace period: %+v", got)
	}
	step(time.Second, "location", `{"latitude":0,"longitude":0.0004}`, false)
	car := tracker.cars[1]
	begin := car.notices(start.Add(driveGrace))
	if len(begin) != 1 || begin[0].kind != driveStart || begin[0].route.first.point != (coordinate{0, 0}) || begin[0].route.last != nil {
		t.Fatalf("wrong start card: %+v", begin)
	}
	step(5*time.Second, "location", `{"latitude":0,"longitude":0.002}`, false)
	step(6*time.Second, "state", "offline", false)
	step(9*time.Second, "state", "driving", false)
	step(10*time.Second, "location", `{"latitude":0,"longitude":0.004}`, false)
	step(11*time.Second, "power", "20", false)
	step(15*time.Second, "state", "online", false)
	step(16*time.Second, "location", `{"latitude":0,"longitude":0.005}`, false)
	end := car.notices(start.Add(17 * time.Second))
	if len(end) != 1 || end[0].kind != driveEnd || end[0].route.last.point != (coordinate{0, 0.005}) {
		t.Fatalf("wrong end card: %+v", end)
	}
	legs := end[0].route.legs
	if len(legs) != 3 || legs[1].wh != 40 || legs[2].from.point.lon != 0.004 {
		t.Fatalf("expected integrated power and no connection across the outage, got %+v", legs)
	}
}

func TestTripBandBoundaries(t *testing.T) {
	style := mapStyle{lowWhKM: 150, highWhKM: 220}
	route := sampleTripEvent(time.Unix(1000, 0), style).route
	legs, distance, levels := route.energyLegs(style.lowWhKM, style.highWhKM)
	var bands []string
	for _, leg := range legs {
		bands = append(bands, levels[leg.band].Label)
	}
	want := []string{"250–300", "250–300", "250–300", "100–150", "100–150", "100–150", "100–150", "100–150", "100–150", "100–150"}
	if !slices.Equal(bands, want) || distance <= 0 {
		t.Fatalf("bands %v, want %v, distance %g", bands, want, distance)
	}

	route.legs[0].measuredSeconds = 0
	legs, _, _ = route.energyLegs(style.lowWhKM, style.highWhKM)
	if legs[0].band != energyMissing {
		t.Fatalf("unmeasured route should be gray, got %v", legs[0].band)
	}

	from := gpsFix{coordinate{0, 179.9}, route.started}
	to := gpsFix{coordinate{0, -179.9}, route.started.Add(90 * time.Second)}
	route.legs = []tripLeg{{from, to, 20, 4000, 90}}
	legs, _, _ = route.energyLegs(style.lowWhKM, style.highWhKM)
	if len(legs) != 2 || !legs[0].to.at.Equal(route.started.Add(time.Minute)) || legs[0].to.point.lon > -179.9 {
		t.Fatalf("should split across time boundary and use short wrap around antimeridian: %+v", legs)
	}
}

func TestTripEnergyScaleTracksPeak(t *testing.T) {
	route := sampleTripEvent(time.Unix(1000, 0), mapStyle{lowWhKM: 150, highWhKM: 220}).route
	for _, peak := range []struct {
		rate float64
		band string
	}{{250, "220–250"}, {418, "400–450"}, {470, "450–500"}} {
		route.legs[0].wh = route.legs[0].km * peak.rate
		for i := range route.legs[1:] {
			leg := &route.legs[i+1]
			leg.wh = leg.km * 100
		}
		legs, _, levels := route.energyLegs(150, 220)
		if got := levels[len(levels)-1].Label; got != peak.band || levels[legs[0].band].Label != peak.band {
			t.Fatalf("for peak %g, got %s and route band %s", peak.rate, got, levels[legs[0].band].Label)
		}
	}
	if low, high := energyShade(250, 150, 220), energyShade(400, 150, 220); high.R >= low.R || high.G >= low.G {
		t.Fatalf("higher bands should use darker colors: %v and %v", low, high)
	}
}

func TestFeishuTripMapUpload(t *testing.T) {
	style := mapStyle{lowWhKM: 150, highWhKM: 220}
	var tokens, images, cards int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			tokens++
			var credentials map[string]string
			if json.NewDecoder(r.Body).Decode(&credentials) != nil || credentials["app_id"] != "app-test" || credentials["app_secret"] != "secret-test" {
				t.Error("invalid app authentication request")
			}
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"t-test","expire":7200}`)
		case "/open-apis/im/v1/images":
			images++
			if r.Header.Get("Authorization") != "Bearer t-test" || r.FormValue("image_type") != "message" {
				t.Error("invalid image upload request")
			}
			file, _, err := r.FormFile("image")
			if err != nil {
				t.Errorf("missing PNG upload: %v", err)
				http.Error(w, "missing image", http.StatusBadRequest)
				return
			}
			defer file.Close()
			img, err := png.Decode(file)
			if err != nil || img.Bounds().Dx() != mapWidth || img.Bounds().Dy() < mapHeight {
				t.Errorf("invalid route PNG: %v", err)
			}
			if images == 2 && err == nil {
				seen := make(map[color.RGBA]bool)
				for y := 0; y < mapHeight; y++ {
					for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
						seen[color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)] = true
					}
				}
				if !seen[energyShade(250, 150, 220)] || !seen[energyShade(100, 150, 220)] || img.Bounds().Dy() <= mapHeight {
					t.Error("rendered route should have red and green pixels")
				}
			}
			fmt.Fprintf(w, `{"code":0,"data":{"image_key":"img_test_%d"}}`, images)
		case "/hook":
			cards++
			var msg feishuMessage
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || msg.Type != "interactive" || msg.Card == nil || msg.Sign == "" {
				t.Errorf("invalid signed card: %+v, %v", msg, err)
				http.Error(w, "invalid card", http.StatusBadRequest)
				return
			}
			key := fmt.Sprintf("img_test_%d", cards)
			if !slices.ContainsFunc(msg.Card.Elements, func(node cardElement) bool { return node.Tag == "img" && node.Image == key }) {
				t.Errorf("card missing embedded image key %s", key)
			}
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	bot := newFeishu(server.URL+"/hook", "signing-key")
	bot.images = &feishuImages{baseURL: server.URL, id: "app-test", secret: "secret-test", client: bot.client}
	end := sampleTripEvent(time.Now(), style)
	begin := event{kind: driveStart, route: &tripMap{started: end.route.started, first: end.route.first}}
	for _, item := range []event{begin, end} {
		if err := bot.sendTrip(t.Context(), item, style, true); err != nil {
			t.Fatal(err)
		}
	}
	if tokens != 1 || images != 2 || cards != 2 {
		t.Fatalf("requests: tokens=%d, images=%d, cards=%d", tokens, images, cards)
	}
}

func TestConfiguredMapTiles(t *testing.T) {
	var tile bytes.Buffer
	fixture := image.NewRGBA(image.Rect(0, 0, tileSize, tileSize))
	if err := png.Encode(&tile, fixture); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(tile.Bytes())
	}))
	defer server.Close()
	style := mapStyle{tileURL: server.URL + "/{z}/{x}/{y}.png", attribution: "Test Map", lowWhKM: 150, highWhKM: 220}
	route := sampleTripEvent(time.Now(), style).route
	legs, _, levels := route.energyLegs(style.lowWhKM, style.highWhKM)
	if _, attribution, err := renderRoute(t.Context(), *route, legs, levels, style); err != nil || attribution != style.attribution {
		t.Fatalf("expected rendered tiles: attribution=%q, err=%v", attribution, err)
	}
}
