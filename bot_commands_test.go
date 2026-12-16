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
	t.Setenv("FEISHU_COMMAND_CHAT_IDS", "oc_allowed")
	t.Setenv("CAR_IDS", "1")
	cfg, err := configWith(map[string]string{"FEISHU_COMMAND_HELP_ALIASES": "菜单, /help,help, 指令"})
	if err != nil {
		t.Fatal(err)
	}
	type reply struct {
		id   string
		card feishuCard
	}
	replies := make(chan reply, 8)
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
		for i, input := range []struct{ chat, text string }{
			{"oc_other", "@_user_1 查车况 1"},
			{"oc_allowed", "@_user_1 查车况 1"},
			{"oc_allowed", "@_user_1 指令"},
			{"oc_allowed", "@_user_1 查指令"},
			{"oc_allowed", "@_user_1 /help"},
			{"oc_other", "@_user_1 菜单"},
			{"oc_allowed", "菜单"},
		} {
			content, err := json.Marshal(map[string]string{"text": input.text})
			if err != nil {
				t.Error(err)
				return
			}
			payload := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"evt_%d","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_type":"user"},"message":{"message_id":"om_test_%d","chat_id":%q,"chat_type":"group","message_type":"text","content":%q,"mentions":[{"key":"@_user_1","mentioned_type":"bot"}]}}}`, i, i, input.chat, content)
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
			len(body.UUID) != 32 || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("invalid Feishu reply: %+v, message ID %s, decode %v", body, r.PathValue("id"), err)
		}
		replies <- reply{id: r.PathValue("id"), card: card}
		fmt.Fprint(w, `{"code":0}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	done := make(chan struct{})
	percent := 73
	go func() {
		defer close(done)
		app := &feishuImages{baseURL: server.URL, id: "cli_test", secret: "test", client: server.Client()}
		serveBotCommands(ctx, cfg, app, nil, func() ([]vehicleSnapshot, bool) {
			return []vehicleSnapshot{{id: 1, name: "演示车辆", state: "charging", battery: &percent}}, true
		})
	}()
	defer func() {
		cancel()
		<-done
	}()
	expected := map[string]string{"om_test_1": "查车况", "om_test_2": "指令列表", "om_test_3": "指令列表", "om_test_4": "指令列表"}
	for len(expected) > 0 {
		select {
		case message := <-replies:
			title, ok := expected[message.id]
			if !ok || message.card.Header.Title.Content != "TeslaMate · "+title {
				t.Fatalf("unexpected reply to %s: %+v", message.id, message.card)
			}
			delete(expected, message.id)
			body, err := json.Marshal(message.card.Elements)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"充电中 · 电量 73%"}
			if title == "指令列表" {
				want = []string{"指令 / 查指令 / 菜单 / help", "查车况 1", "查充电", "最近行程", "本月电费", "需配置 TeslaMate PostgreSQL"}
			}
			for _, text := range want {
				if !strings.Contains(string(body), text) {
					t.Errorf("reply to %s is missing %q: %s", message.id, text, body)
				}
			}
		case <-ctx.Done():
			t.Fatalf("missing replies: %v", expected)
		}
	}
	select {
	case <-replies:
		t.Fatal("an unlisted group or a message without a mention received a reply")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestFeishuHelpAliasCannotOverrideVehicleCommand(t *testing.T) {
	if _, err := configWith(map[string]string{"FEISHU_COMMAND_HELP_ALIASES": "/查车况"}); err == nil || !strings.Contains(err.Error(), "FEISHU_COMMAND_HELP_ALIASES") {
		t.Fatalf("expected a help alias configuration error, got %v", err)
	}
}
