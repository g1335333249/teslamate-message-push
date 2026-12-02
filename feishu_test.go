package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFeishuWebhook(t *testing.T) {
	const secret = "test-signing-key"
	card := connectionTestCard()
	cases := []struct {
		status int
		body   string
		retry  bool
		ok     bool
	}{
		{200, `{"code":0}`, false, true},
		{200, `{"StatusCode":0}`, false, true},
		{200, `{"code":19021,"StatusCode":0}`, false, false},
		{200, `{"code":11232}`, true, false},
		{200, `{}`, false, false},
		{429, ``, true, false},
		{503, ``, true, false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d %s", tc.status, tc.body), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload feishuMessage
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Errorf("invalid body: %v", err)
				}
				digest := hmac.New(sha256.New, []byte(payload.Timestamp+"\n"+secret)).Sum(nil)
				if payload.Timestamp == "" || payload.Sign != base64.StdEncoding.EncodeToString(digest) {
					t.Error("missing or invalid signature")
				}
				if r.Method != "POST" || payload.Type != "interactive" || payload.Card == nil || payload.Card.Header.Title != card.Header.Title {
					t.Errorf("unexpected message: %+v", payload)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			retry, err := newFeishu(server.URL, secret).post(t.Context(), card)
			if retry != tc.retry || (err == nil) != tc.ok {
				t.Errorf("post returned (%v, %v), want retry=%v and success=%v", retry, err, tc.retry, tc.ok)
			}
		})
	}
}

func TestFeishuVehicleEventCards(t *testing.T) {
	level := 77
	cases := []struct {
		kind, palette string
	}{
		{driveStart, "blue"}, {driveEnd, "green"}, {chargeStart, "blue"}, {chargeEnd, "green"},
		{lowBattery, "red"}, {updateAvailable, "purple"}, {sentryEnergy, "orange"},
	}
	if len(cases) != len(eventTitles) {
		t.Fatal("add a delivery assertion for each vehicle event")
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var message feishuMessage
				if err := json.NewDecoder(r.Body).Decode(&message); err != nil || message.Type != "interactive" || message.Card == nil {
					t.Errorf("expected a card, got %+v (%v)", message, err)
					http.Error(w, "invalid test request", http.StatusBadRequest)
					return
				}
				card := message.Card
				if card.Header.Title.Content != "TeslaMate · "+eventTitles[tc.kind] || card.Header.Template != tc.palette {
					t.Errorf("unexpected card header: %+v", card.Header)
				}
				if tc.kind == sentryEnergy {
					if len(card.Elements) != 4 || !strings.Contains(card.Elements[1].Content, "**下降 3 个百分点**") ||
						!strings.Contains(card.Elements[1].Content, "1.80 kWh") || len(card.Elements[2].Columns) != 2 {
						t.Errorf("Sentry alert missing the highlighted drop or battery comparison: %+v", card.Elements)
					} else if !strings.Contains(card.Elements[2].Columns[0].Elements[0].Content, "**80%**") ||
						!strings.Contains(card.Elements[2].Columns[1].Elements[0].Content, "**77%**") {
						t.Error("Sentry alert has incorrect battery readings")
					}
				}
				fmt.Fprint(w, `{"code":0}`)
			}))
			defer server.Close()

			item := event{kind: tc.kind, carID: 1, battery: &level}
			if tc.kind == driveEnd {
				item.route = sampleTripEvent(time.Now(), mapStyle{lowWhKM: 150, highWhKM: 220}).route
			}
			if tc.kind == sentryEnergy {
				item.sentry = &sentryAlert{from: 80, to: 77, capacity: 60}
			}
			if err := newFeishu(server.URL, "").sendEvent(t.Context(), item, mapStyle{lowWhKM: 150, highWhKM: 220}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
