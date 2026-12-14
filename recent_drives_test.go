package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHistoricalDriveMetricsUseReportTimezone(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 15, 45, 15, 0, time.UTC)
	from, to := 80, 75
	startRange, endRange := 420.0, 395.0
	d := historicalDrive{
		carID: 1, carName: "测试车", start: start, end: start.Add(30*time.Minute + 10*time.Second),
		distance:     sql.NullFloat64{Float64: 25, Valid: true},
		energy:       sql.NullFloat64{Float64: 4.5, Valid: true},
		startReading: tripReadings{battery: &from, ratedRangeKM: &startRange},
		endReading:   tripReadings{battery: &to, ratedRangeKM: &endRange},
	}
	rows := historicalDriveMetrics(d, zone)
	want := []string{
		"开始时间", "2026-12-01", "23:45:15", "结束时间", "2026-12-02", "00:15:25",
		"30 分钟 10 秒", "25.00 km", "49.7 km/h", "4.50 kWh", "180 Wh/km",
		"下降5%", "80% → 75%", "420.0 → 395.0 km", "减少 25.0 km",
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range want {
		if !strings.Contains(string(data), part) {
			t.Errorf("card missing %q: %s", part, data)
		}
	}
	d.energy = sql.NullFloat64{}
	d.distance = sql.NullFloat64{Float64: 0, Valid: true}
	rows = historicalDriveMetrics(d, zone)
	if content := rows[3].Columns[1].Elements[0].Content; !strings.Contains(content, "平均能耗暂无数据") {
		t.Fatalf("missing data should remain explicit: %s", content)
	}
}

func TestHistoricalDriveRangeAchievementUsesGPSLegs(t *testing.T) {
	start := time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	trace := trip{started: start, ended: end}
	trace.location(coordinate{}, start)
	trace.location(coordinate{lon: 0.8035 / 6371 * 180 / math.Pi}, start.Add(30*time.Second))
	trace.location(coordinate{lon: 1.607 / 6371 * 180 / math.Pi}, end)
	from, to := 420.0, 418.0
	d := historicalDrive{
		carID: 1, start: start, end: end, distance: sql.NullFloat64{Float64: 2.5, Valid: true},
		startReading: tripReadings{ratedRangeKM: &from}, endReading: tripReadings{ratedRangeKM: &to},
		route: trace.mapSnapshot(),
	}
	rows := historicalDriveMetrics(d, time.UTC)
	if got := rows[len(rows)-1].Content; !strings.Contains(got, "**80.35%**") || !strings.Contains(got, "GPS 里程 1.61 km") {
		t.Fatalf("expected the sum of GPS legs in the card, got %q", got)
	}

	d.route.gaps = 1
	rows = historicalDriveMetrics(d, time.UTC)
	if got := rows[len(rows)-1].Content; !strings.Contains(got, "**暂无数据**") {
		t.Fatalf("expected unavailable with a GPS gap even when the drive has a database distance, got %q", got)
	}
}

func TestHistoricalRouteCardUploadsMapAndKeepsLinksOnFailure(t *testing.T) {
	style := mapStyle{lowWhKM: 150, highWhKM: 220}
	d := historicalDrive{id: 5, origin: "家", destination: "公司", route: *sampleTripEvent(time.Now(), style).route}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"code":0,"tenant_access_token":"test-token","expire":7200}`)
	})
	mux.HandleFunc("POST /open-apis/im/v1/images", func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("image")
		if err != nil {
			t.Errorf("could not read image upload: %v", err)
			http.Error(w, "missing image", http.StatusBadRequest)
			return
		}
		defer file.Close()
		if _, err := png.Decode(file); err != nil {
			t.Errorf("image is not a valid PNG: %v", err)
		}
		fmt.Fprint(w, `{"code":0,"data":{"image_key":"img_history"}}`)
	})
	server := httptest.NewServer(mux)
	app := &feishuImages{baseURL: server.URL, id: "test-app", secret: "test", client: server.Client()}
	elements := historicalRouteElements(t.Context(), d, style, app)
	server.Close()
	if !slices.ContainsFunc(elements, func(e cardElement) bool { return e.Tag == "img" && e.Image == "img_history" }) {
		t.Fatalf("card missing route image: %+v", elements)
	}
	if !strings.Contains(elements[0].Text.Content, "A 起点 · 家\nB 终点 · 公司") {
		t.Fatalf("wrong start or end label: %s", elements[0].Text.Content)
	}
	fallback := historicalRouteElements(t.Context(), d, style, app)
	if !slices.ContainsFunc(fallback, func(e cardElement) bool {
		return e.Tag == "note" && e.Notes[0].Content == "路线图片暂时无法上传。"
	}) {
		t.Fatalf("missing image fallback note: %+v", fallback)
	}
	for _, result := range [][]cardElement{elements, fallback} {
		actions := result[len(result)-1].Actions
		if len(actions) != 2 || !strings.Contains(actions[0].URL, "mlat=0.000000&mlon=0.000000") ||
			!strings.Contains(actions[1].URL, "mlat=0.001000&mlon=0.020000") {
			t.Fatalf("wrong start or end map links: %+v", actions)
		}
	}
}
