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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

const (
	botHelpCommand = "指令"
	botHelpAlias   = "查指令"
)

var vehicleCommands = []struct {
	name, description string
	needsPostgres     bool
}{
	{"查停车", "本次停车时长、耗电与费用。", false},
	{"查服务", "采集、数据库、地图配置与消息投递状态。", false},
	{"查配置", "查看已启用功能和阈值。", false},
	{"查电池健康", "容量趋势、循环和快充占比。", true},
	{"查充电记录", "近期充电曲线和功率。", true},
	{"查续航", "根据近 30 天能耗估算剩余里程。", true},
	{"查通勤", "常走路线与出发时段对比。", true},
	{"查排行榜", "行程与充电地点排行。", true},
	{"查历史", "指定日期总结，例如 查历史 2026-12-01。", true},
	{"查行程", "指定日期行程，例如 查行程 2026-12-01。", true},
	{"查本年电费", "本年累计费用与充电分类。", true},
	{"查车况", "查看电量、续航、门窗、温度和车辆状态。", false},
	{"查充电", "查看插枪状态、充电功率、目标电量和预计完成时间。", false},
	{"查位置", "查看最近定位、停车时长和导航入口。", false},
	{"查胎压", "查看四轮胎压及异常。", false},
	{"查哨兵", "查看哨兵状态和停车掉电速度。", false},
	{"实时行程", "查看行驶进度、导航与实时地图。", false},
	{"最近充电", "查看最近 3 次已结束的充电。", true},
	{"查电池", "查看可用容量和满电续航趋势。", true},
	{"查能耗", "对比近 7 天和近 30 天的能耗。", true},
	{"今日总结", "今天零点至今。", true},
	{"昨日总结", "昨天整个自然日。", true},
	{"本周总结", "本周一零点至今。", true},
	{"本月总结", "本月一日零点至今。", true},
	{"年度总结", "今年一月一日至今。", true},
	{"最近行程", "查看最近 3 次行程的详情和地图。", true},
	{"本月电费", "查看本月至今已结束的充电费用和分类明细。", true},
}

func historyCommand(name string) bool {
	for _, command := range vehicleCommands {
		if command.name == name {
			return command.needsPostgres
		}
	}
	return false
}

func isVehicleCommand(name string) bool {
	for _, command := range vehicleCommands {
		if command.name == name {
			return true
		}
	}
	return false
}

type botCommand struct {
	page      int
	date      string
	messageID string
	name      string
	carID     int
}

func parseBotCommand(p *larkim.P2MessageReceiveV1, cfg config) (botCommand, bool) {
	if p == nil || p.Event == nil || p.Event.Message == nil || p.Event.Sender == nil ||
		p.Event.Sender.SenderType == nil || *p.Event.Sender.SenderType != "user" {
		return botCommand{}, false
	}
	if len(cfg.commandUsers) > 0 {
		sender := p.Event.Sender.SenderId
		if sender == nil || sender.OpenId == nil || !cfg.commandUsers[*sender.OpenId] {
			return botCommand{}, false
		}
	}
	msg := p.Event.Message
	if msg.ChatType == nil || *msg.ChatType != "group" || msg.ChatId == nil || !cfg.commandChats[*msg.ChatId] ||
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
	if !mentioned || len(fields) == 0 || len(fields) > 4 {
		return botCommand{}, false
	}
	cmd := botCommand{messageID: *msg.MessageId, name: strings.TrimPrefix(fields[0], "/")}
	if cmd.name == botHelpCommand || cmd.name == botHelpAlias || slices.Contains(cfg.helpAliases, cmd.name) {
		cmd.name = botHelpCommand
		return cmd, len(fields) == 1
	}
	if !isVehicleCommand(cmd.name) {
		return botCommand{}, false
	}
	if cmd.name == "查历史" || cmd.name == "查行程" {
		if len(fields) > 1 {
			cmd.date = fields[1]
			fields = append(fields[:1], fields[2:]...)
			if len(fields) > 1 && cmd.name == "查行程" && strings.HasPrefix(fields[1], "第") && strings.HasSuffix(fields[1], "页") {
				page, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(fields[1], "第"), "页"))
				if err != nil || page < 1 {
					return botCommand{}, false
				}
				cmd.page = page
				fields = append(fields[:1], fields[2:]...)
			}
		}
	}
	if len(fields) > 2 {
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
	session        parkingSession
	id             int
	name, state    string
	offline        bool
	battery        *int
	batteryAt      time.Time
	ratedRangeKM   *float64
	charge         chargeWatch
	telemetry      vehicleTelemetry
	tires          tireWatch
	odometer       *float64
	fix            *coordinate
	fence          string
	nav            *activeNavigation
	route          *tripMap
	locked, sentry *bool
	startBattery   *int
	parking        parkingObservation
	issues         []string
	doorsKnown     bool
}

func serveBotCommands(ctx context.Context, cfg config, app *feishuImages, db *sql.DB, snapshots func() ([]vehicleSnapshot, bool)) {
	// Keep expensive database and map work off the live query path.
	live, history := make(chan botCommand, 32), make(chan botCommand, 32)
	handler := dispatcher.NewEventDispatcher("", "").OnP2MessageReceiveV1(func(ctx context.Context, p *larkim.P2MessageReceiveV1) error {
		command, ok := parseBotCommand(p, cfg)
		if !ok {
			return nil
		}
		requests := live
		if historyCommand(command.name) {
			requests = history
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
	var workers sync.WaitGroup
	for _, requests := range []chan botCommand{live, history} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			reply := &feishuImages{baseURL: app.baseURL, id: app.id, secret: app.secret, client: app.client, cache: &routeImageCache{}}
			for {
				select {
				case <-ctx.Done():
					return
				case cmd := <-requests:
					card := vehicleQueryCard(ctx, cmd, cfg, db, reply, snapshots, time.Now().In(cfg.reportZone))
					replyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
					if err := reply.replyCard(replyCtx, cmd.messageID, card); err != nil && ctx.Err() == nil {
						log.Printf("Feishu query reply failed: %v", err)
					}
					cancel()
				}
			}
		}()
	}
	workers.Wait()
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

func vehicleQueryCard(ctx context.Context, cmd botCommand, cfg config, db *sql.DB, app *feishuImages, snapshots func() ([]vehicleSnapshot, bool), now time.Time) feishuCard {
	if cmd.name == botHelpCommand {
		return botHelpCard(cfg.helpAliases, db != nil)
	}
	selected := cfg.carIDs
	card := newTeslaMateCard(cmd.name, "blue")
	if cmd.carID != 0 {
		if len(selected) > 0 && !selected[cmd.carID] {
			card.Elements = append(card.Elements, cardNote("这辆车不在当前服务的查询范围。"))
			return card
		}
		selected = map[int]bool{cmd.carID: true}
	}
	cfg.carIDs = selected
	if cmd.name == "查服务" || cmd.name == "查配置" {
		return serviceCard(cmd.name, cfg, db != nil)
	}
	if !historyCommand(cmd.name) {
		vehicles, connected := snapshots()
		sort.Slice(vehicles, func(i, j int) bool { return vehicles[i].id < vehicles[j].id })
		for _, car := range vehicles {
			if len(selected) > 0 && !selected[car.id] {
				continue
			}
			if len(card.Elements) > 0 {
				card.Elements = append(card.Elements, cardElement{Tag: "hr"})
			}
			if cmd.name == "查充电" {
				appendChargingProgress(&card, car, connected, now)
				continue
			}
			label := vehicleStates[car.state]
			if car.offline || !connected {
				label = "离线"
			}
			if label == "" {
				label = "状态未知"
			}
			battery := "电量暂无读数"
			if car.battery != nil {
				battery = fmt.Sprintf("电量 %d%%", *car.battery)
			}
			if car.ratedRangeKM != nil {
				battery += fmt.Sprintf(" · 表显续航 %.1f km", *car.ratedRangeKM)
			}
			card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(displayCar(car.id, car.name) + " · " + label + " · " + battery)})
			switch cmd.name {
			case "查车况":
				car.appendStatus(&card)
			case "查位置":
				car.appendPosition(ctx, &card, cfg.mapStyle, now)
			case "查胎压":
				car.appendTires(&card)
			case "实时行程":
				car.appendLiveTrip(&card, connected, cfg.mapStyle, now)
			case "查停车":
				car.session.append(&card, car, cfg, now)
			case "查哨兵":
				car.appendParking(&card, now)
			}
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
		card.Elements = append(card.Elements, cardNote("请先配置 TeslaMate PostgreSQL 以查询历史数据。"))
		return card
	}
	var err error
	switch cmd.name {
	case "查历史", "查行程":
		start, e := time.ParseInLocation("2006-01-02", cmd.date, now.Location())
		if e != nil || start.After(now) {
			card.Elements = append(card.Elements, cardNote("请提供有效日期，例如 "+cmd.name+" 2026-12-01 #1。"))
			return card
		}
		w := reportWindow{kind: daily, start: start, end: minTime(now, start.AddDate(0, 0, 1))}
		if cmd.name == "查历史" {
			var report feishuCard
			report, _, err = buildUsageReport(ctx, cfg, cfg.store, db, w)
			if err == nil {
				report.Header.Title = card.Header.Title
				return report
			}
		} else {
			err = appendDayDrives(ctx, &card, db, cfg, w, cmd)
		}
	case "查续航", "查通勤", "查排行榜":
		err = appendAnalysis(ctx, &card, cmd.name, db, cfg, now, snapshots)
	case "今日总结", "昨日总结", "本周总结", "本月总结", "年度总结":
		cfg.carIDs = selected
		var report feishuCard
		report, _, err = buildUsageReport(ctx, cfg, cfg.store, db, commandWindow(cmd.name, now))
		if err == nil {
			report.Header.Title = card.Header.Title
			return report
		}
	case "查电池", "查电池健康":
		cfg.carIDs = selected
		err = appendBatteryQuery(ctx, &card, db, cfg, now)
	case "查能耗":
		err = appendEnergyQuery(ctx, &card, db, selected, now)
	case "最近充电", "查充电记录":
		err = appendRecentCharges(ctx, &card, db, selected, now.Location(), cfg)
	case "最近行程":
		err = appendRecentDrives(ctx, &card, db, selected, now.Location(), cfg, app)
	case "本月电费", "查本年电费":
		queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		start := midnight(now).AddDate(0, 0, 1-now.Day())
		if cmd.name == "查本年电费" {
			start = commandWindow("年度总结", now).start
		}
		card.Elements = append(card.Elements, cardNote(start.Format("2006-01-02 15:04")+" → "+now.Format("01-02 15:04")))
		var groups map[int][]chargeGroup
		groups, err = readChargeBreakdown(queryCtx, db, reportWindow{start: start, end: now}, selected, cfg.homeChargingIDs)
		estimates, _ := estimatedHomeCosts(queryCtx, db, cfg, reportWindow{start: start, end: now})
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
			if estimates[id].sessions > 0 {
				card.Elements = append(card.Elements, cardNote(estimates[id].line()))
			}
			appendChargeGroups(&card, groups[id])
		}
		if len(ids) == 0 && err == nil {
			card.Elements = append(card.Elements, cardNote("本期暂无已结束的充电记录。"))
		}
	}
	if err != nil {
		log.Printf("TeslaMate command query failed: %v", err)
		card.Elements = append(card.Elements, cardNote("暂时无法读取 TeslaMate 数据，请稍后再试。"))
	}
	return card
}

func botHelpCard(aliases []string, hasPostgres bool) feishuCard {
	card := newTeslaMateCard("指令列表", "blue")
	card.Elements = append(card.Elements, cardNote("@应用机器人后发送指令名称。多车查询可加车辆 ID，例如「查车况 1」。"))
	helpNames := strings.Join(append([]string{botHelpCommand, botHelpAlias}, aliases...), " / ")
	card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(helpNames + " · 查看本列表。")})
	for _, history := range []bool{false, true} {
		title := "实时查询"
		if history {
			title = "历史与统计"
		}
		lines := []string{"**" + title + "**"}
		for _, command := range vehicleCommands {
			if command.needsPostgres != history {
				continue
			}
			detail := "**" + command.name + "**　" + command.description
			lines = append(lines, detail)
		}
		if history && !hasPostgres {
			lines = append(lines, "需配置 TeslaMate PostgreSQL")
		}
		card.Elements = append(card.Elements, cardElement{Tag: "markdown", Content: strings.Join(lines, "\n")})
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
