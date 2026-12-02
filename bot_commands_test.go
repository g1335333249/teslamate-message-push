package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

func TestFeishuGroupCommandOverWebSocket(t *testing.T) {
	replies := make(chan feishuCard, 3)
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+larkws.GenEndpointUri, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(larkws.EndpointResp{Data: &larkws.Endpoint{Url: "ws://" + r.Host + "/socket?device_id=1&service_id=2"}})
	})
	mux.HandleFunc("GET /socket", func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("test websocket upgrade: %v", err)
			return
		}
		defer ws.Close()
		for i, chat := range []string{"oc_other", "oc_allowed"} {
			payload := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"evt_%d","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_type":"user"},"message":{"message_id":"om_test_%d","chat_id":%q,"chat_type":"group","message_type":"text","content":"{\"text\":\"@_user_1 查车况 1\"}","mentions":[{"key":"@_user_1","mentioned_type":"bot"}]}}}`, i, i, chat)
			frame := larkws.Frame{Method: int32(larkws.FrameTypeData), Service: 2, Headers: []larkws.Header{
				{Key: larkws.HeaderType, Value: "event"}, {Key: larkws.HeaderMessageID, Value: fmt.Sprintf("evt_%d", i)},
				{Key: larkws.HeaderSum, Value: "1"}, {Key: larkws.HeaderSeq, Value: "0"},
			}, Payload: []byte(payload)}
			data, err := frame.Marshal()
			if err != nil {
				t.Errorf("marshal test frame: %v", err)
				return
			}
			if err := ws.WriteMessage(websocket.BinaryMessage, data); err != nil {
				t.Errorf("write test frame: %v", err)
				return
			}
		}
		ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		// Keep the SDK connection open until the client closes it.
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	})
	mux.HandleFunc("POST /open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"code":0,"tenant_access_token":"test-token","expire":7200}`)
	})
	mux.HandleFunc("POST /open-apis/im/v1/messages/{id}/reply", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ MsgType, Content, UUID string }
		var raw map[string]string
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
		}
		body.MsgType, body.Content, body.UUID = raw["msg_type"], raw["content"], raw["uuid"]
		var card feishuCard
		if err := json.Unmarshal([]byte(body.Content), &card); err != nil || body.MsgType != "interactive" ||
			len(body.UUID) != 32 || r.PathValue("id") != "om_test_1" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("invalid Feishu reply: %+v, message ID %s, decode %v", body, r.PathValue("id"), err)
		}
		replies <- card
		fmt.Fprint(w, `{"code":0}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	done := make(chan struct{})
	percent := 73
	go func() {
		defer close(done)
		cfg := config{commandChats: map[string]bool{"oc_allowed": true}, carIDs: map[int]bool{1: true}, reportZone: time.UTC}
		app := &feishuImages{baseURL: server.URL, id: "cli_test", secret: "test", client: server.Client()}
		serveBotCommands(ctx, cfg, app, nil, func() ([]vehicleSnapshot, bool) {
			return []vehicleSnapshot{{id: 1, name: "演示车辆", state: "charging", battery: &percent}}, true
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case card := <-replies:
		if card.Header.Title.Content != "TeslaMate · 查车况" || len(card.Elements) == 0 ||
			card.Elements[0].Text == nil || !strings.Contains(card.Elements[0].Text.Content, "充电中 · 电量 73%") {
			t.Fatalf("wrong vehicle reply: %+v", card)
		}
	case <-ctx.Done():
		t.Fatal("Feishu command did not send a reply")
	}
	select {
	case <-replies:
		t.Fatal("an unlisted group received a reply")
	case <-time.After(100 * time.Millisecond):
	}
}
