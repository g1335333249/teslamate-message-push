package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

type botCommand struct {
	messageID string
	name      string
	carID     int
}

func parseBotCommand(p *larkim.P2MessageReceiveV1, chats map[string]bool) (botCommand, bool) {
	if p == nil || p.Event == nil || p.Event.Message == nil || p.Event.Sender == nil ||
		p.Event.Sender.SenderType == nil || *p.Event.Sender.SenderType != "user" {
		return botCommand{}, false
	}
	msg := p.Event.Message
	if msg.ChatType == nil || *msg.ChatType != "group" || msg.ChatId == nil || !chats[*msg.ChatId] ||
		msg.MessageType == nil || *msg.MessageType != "text" || msg.Content == nil || msg.MessageId == nil ||
		!strings.HasPrefix(*msg.MessageId, "om_") {
		return botCommand{}, false
	}
	var content struct{ Text string }
	if err := json.Unmarshal([]byte(*msg.Content), &content); err != nil {
		return botCommand{}, false
	}
	mentioned := false
	for _, mention := range msg.Mentions {
		if mention == nil || mention.Key == nil || !strings.HasPrefix(*mention.Key, "@_") {
			continue
		}
		mentioned = mentioned || (strings.Contains(content.Text, *mention.Key) &&
			(mention.MentionedType == nil || *mention.MentionedType == "bot"))
		content.Text = strings.ReplaceAll(content.Text, *mention.Key, " ")
	}
	fields := strings.Fields(content.Text)
	if !mentioned || len(fields) == 0 || len(fields) > 2 {
		return botCommand{}, false
	}
	cmd := botCommand{messageID: *msg.MessageId, name: strings.TrimPrefix(fields[0], "/")}
	switch cmd.name {
	case "查车况", "最近行程", "本月电费":
	default:
		return botCommand{}, false
	}
	if len(fields) == 2 {
		id, err := strconv.Atoi(strings.TrimPrefix(fields[1], "#"))
		if err != nil || id <= 0 {
			return botCommand{}, false
		}
		cmd.carID = id
	}
	return cmd, true
}

type vehicleSnapshot struct {
	id          int
	name, state string
	battery     *int
	batteryAt   time.Time
}

func serveBotCommands(ctx context.Context, cfg config, app *feishuImages, db *sql.DB, snapshots func() ([]vehicleSnapshot, bool)) {
	// The callback acknowledges the event immediately. A dedicated worker owns
	// the reply token and serializes database reads and outbound replies.
	requests := make(chan botCommand, 32)
	handler := dispatcher.NewEventDispatcher("", "").OnP2MessageReceiveV1(func(ctx context.Context, p *larkim.P2MessageReceiveV1) error {
		command, ok := parseBotCommand(p, cfg.commandChats)
		if !ok {
			return nil
		}
		select {
		case requests <- command:
			return nil
		default:
			return fmt.Errorf("vehicle query queue is full")
		}
	})
	done := make(chan struct{})
	sessionCtx, stop := context.WithCancel(ctx)
	defer func() {
		stop()
		<-done
	}()
	go func() {
		defer close(done)
		for sessionCtx.Err() == nil {
			client := larkws.NewClient(app.id, app.secret, larkws.WithDomain(app.baseURL),
				larkws.WithHttpClient(app.client), larkws.WithEventHandler(handler),
				larkws.WithOnReady(func() { log.Print("Feishu query connection ready") }))
			if err := client.Start(sessionCtx); err != nil && sessionCtx.Err() == nil {
				log.Print("Feishu query connection stopped, retrying in 30 seconds")
			}
			select {
			case <-sessionCtx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
	}()
	reply := &feishuImages{baseURL: app.baseURL, id: app.id, secret: app.secret, client: app.client}
	for {
		select {
		case <-ctx.Done():
			return
		case cmd := <-requests:
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			card := vehicleQueryCard(callCtx, cmd, cfg, db, snapshots, time.Now().In(cfg.reportZone))
			if err := reply.replyCard(callCtx, cmd.messageID, card); err != nil && ctx.Err() == nil {
				log.Printf("Feishu query reply failed: %v", err)
			}
			cancel()
		}
	}
}

func (f *feishuImages) replyCard(ctx context.Context, messageID string, card feishuCard) error {
	content, err := json.Marshal(card)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(messageID))
	body, err := json.Marshal(map[string]string{
		"msg_type": "interactive", "content": string(content), "uuid": hex.EncodeToString(digest[:16]),
	})
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := f.ensureToken(ctx); err != nil {
			return err
		}
		var result struct{ Code *int }
		status, err := f.call(ctx, "/open-apis/im/v1/messages/"+url.PathEscape(messageID)+"/reply", "application/json", body, f.token, &result)
		if attempt == 0 && (status == http.StatusUnauthorized || (result.Code != nil && (*result.Code == 99991663 || *result.Code == 99991668))) {
			f.token = ""
			continue
		}
		if err != nil {
			return err
		}
		if result.Code == nil {
			return fmt.Errorf("Feishu reply API returned no status code")
		}
		if *result.Code != 0 {
			return fmt.Errorf("Feishu reply API returned code %d", *result.Code)
		}
		return nil
	}
	return fmt.Errorf("Feishu reply authorization failed")
}

func vehicleQueryCard(ctx context.Context, cmd botCommand, cfg config, db *sql.DB, snapshots func() ([]vehicleSnapshot, bool), now time.Time) feishuCard {
	selected := cfg.carIDs
	card := newTeslaMateCard(cmd.name, "blue")
	if cmd.carID != 0 {
		if len(selected) > 0 && !selected[cmd.carID] {
			card.Elements = append(card.Elements, cardNote("这辆车不在当前服务的查询范围。"))
			return card
		}
		selected = map[int]bool{cmd.carID: true}
	}
	if cmd.name == "查车况" {
		vehicles, connected := snapshots()
		sort.Slice(vehicles, func(i, j int) bool { return vehicles[i].id < vehicles[j].id })
		for _, car := range vehicles {
			if len(selected) > 0 && !selected[car.id] {
				continue
			}
			label := vehicleStates[car.state]
			if label == "" {
				label = "状态未知"
			}
			battery := "电量暂无读数"
			if car.battery != nil {
				battery = fmt.Sprintf("电量 %d%%", *car.battery)
			}
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(car.id, car.name) + " · " + label + " · " + battery)})
			if !car.batteryAt.IsZero() {
				card.Elements = append(card.Elements, cardNote("本服务最近收到电量数据 "+car.batteryAt.In(now.Location()).Format("01-02 15:04")))
			}
		}
		if len(card.Elements) == 0 {
			card.Elements = append(card.Elements, cardNote("暂无这辆车的 MQTT 读数。"))
		} else if !connected {
			card.Elements = append(card.Elements, cardNote("MQTT 当前断线，显示断线前的记录。"))
		} else {
			card.Elements = append(card.Elements, cardNote("显示 TeslaMate 最近记录，休眠车辆的读数可能较早。"))
		}
		return card
	}
	if db == nil {
		card.Elements = append(card.Elements, cardNote("配置 TeslaMate PostgreSQL 后可查询历史行程和充电费用。"))
		return card
	}
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var err error
	switch cmd.name {
	case "最近行程":
		err = appendRecentDrives(queryCtx, &card, db, selected, now.Location())
	case "本月电费":
		start := midnight(now).AddDate(0, 0, 1-now.Day())
		card.Elements = append(card.Elements, cardNote(start.Format("2006-01-02 15:04")+" → "+now.Format("01-02 15:04")))
		var groups map[int][]chargeGroup
		groups, err = readChargeBreakdown(queryCtx, db, reportWindow{start: start, end: now}, selected, cfg.homeChargingIDs)
		ids := make([]int, 0, len(groups))
		for id := range groups {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		vehicles, _ := snapshots()
		names := make(map[int]string, len(vehicles))
		for _, car := range vehicles {
			names[car.id] = car.name
		}
		for _, id := range ids {
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(id, names[id]))})
			var total float64
			var priced, sessionCount int
			for _, group := range groups[id] {
				total += group.cost
				priced += group.priced
				sessionCount += group.sessions
			}
			if priced > 0 {
				card.Elements = append(card.Elements, cardNote(fmt.Sprintf("已记录费用 %.2f（%d/%d 次）", total, priced, sessionCount)))
			}
			appendChargeGroups(&card, groups[id])
		}
		if len(ids) == 0 && err == nil {
			card.Elements = append(card.Elements, cardNote("本月暂无已结束的充电记录。"))
		}
	}
	if err != nil {
		log.Printf("TeslaMate command query failed: %v", err)
		card.Elements = append(card.Elements, cardNote("暂时无法读取 TeslaMate 数据，请稍后再试。"))
	}
	return card
}

var vehicleStates = map[string]string{
	"online": "在线", "asleep": "休眠", "offline": "离线", "suspended": "暂停采集",
	"driving": "行驶中", "charging": "充电中", "updating": "更新中",
}

func displayCar(id int, name string) string {
	if name == "" {
		return fmt.Sprintf("车辆 #%d", id)
	}
	return fmt.Sprintf("%s · #%d", name, id)
}

func appendRecentDrives(ctx context.Context, card *feishuCard, db *sql.DB, selected map[int]bool, zone *time.Location) error {
	rows, err := db.QueryContext(ctx, `
SELECT c.id, coalesce(c.name, ''), d.start_date, d.end_date, d.distance
FROM drives d JOIN cars c ON c.id = d.car_id
WHERE d.end_date IS NOT NULL AND ($1::int[] IS NULL OR c.id = ANY($1))
ORDER BY d.end_date DESC, d.id DESC
LIMIT 3`, sqlIDs(selected))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var name string
		var start, end time.Time
		var distance sql.NullFloat64
		if err := rows.Scan(&id, &name, &start, &end, &distance); err != nil {
			return err
		}
		km := "暂无里程"
		if distance.Valid && distance.Float64 >= 0 {
			km = fmt.Sprintf("%.2f km", distance.Float64)
		}
		description := fmt.Sprintf("%s · %s · %s · %s", displayCar(id, name),
			end.In(zone).Format("01-02 15:04"), km, formatDurationMinutes(int(end.Sub(start).Round(time.Minute)/time.Minute)))
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(description)})
	}
	if len(card.Elements) == 0 && rows.Err() == nil {
		card.Elements = append(card.Elements, cardNote("暂无已结束的行程。"))
	}
	return rows.Err()
}
