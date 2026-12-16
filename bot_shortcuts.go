package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

var naturalDates = regexp.MustCompile("^([0-9]{4})[-年]([0-9]{1,2})[-月]([0-9]{1,2})日?(到|至)(([0-9]{4})[-年])?([0-9]{1,2})[-月]([0-9]{1,2})日?(的)?(用车)?总结$")
var naturalDays = regexp.MustCompile("^最近([0-9]{1,3})天(哨兵耗了多少电|开了多少公里|用车总结)$")

func naturalQuery(s string, now time.Time) (botCommand, bool) {
	s = strings.TrimRight(strings.Join(strings.Fields(s), ""), "？?")
	names := map[string]string{
		"昨天开了多少公里": "昨日总结", "今天开了多少公里": "今日总结", "这个月充了多少钱": "本月电费", "本月充了多少钱": "本月电费",
		"上次充满电后跑了多远": "查本轮", "上次充电后跑了多远": "查本轮", "今年一共省了多少钱": "年度总结",
		"哪一天耗电最多": "查耗电峰值", "最近一次充电用了多久": "最近充电", "上周去过哪些地方": "查上周足迹",
	}
	if name := names[s]; name != "" {
		return botCommand{name: name}, true
	}
	if m := naturalDays.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > 366 {
			return botCommand{}, false
		}
		return botCommand{name: "查历史", date: midnight(now).AddDate(0, 0, 1-n).Format(time.DateOnly), end: now.Format(time.DateOnly)}, true
	}
	if m := naturalDates.FindStringSubmatch(s); m != nil {
		if m[6] == "" {
			m[6] = m[1]
		}
		day := func(y, m, d string) string { return fmt.Sprintf("%s-%02s-%02s", y, m, d) }
		return botCommand{name: "查历史", date: day(m[1], m[2], m[3]), end: day(m[6], m[7], m[8])}, true
	}
	return botCommand{}, false
}

func queryScope(c config, user string) (config, bool) {
	if !c.on("commands") || len(c.commandUsers) > 0 && !c.commandUsers[user] {
		return c, false
	}
	if !c.on("roles") {
		return c, true
	}
	for line := range strings.SplitSeq(c.value("access"), "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		if user == k && user != "" {
			ids, e := idList(v, "车辆范围")
			c.carIDs = ids
			return c, e == nil && len(ids) > 0
		}
	}
	return c, false
}

func pastHighlight(ctx context.Context, db *sql.DB, c config, card *feishuCard, now time.Time, places bool) error {
	w := reportWindow{start: midnight(now).AddDate(0, 0, -29), end: now}
	if places {
		if c.on("privacy") || !c.on("footprint") {
			card.Elements = append(card.Elements, cardNote("地点展示已关闭"))
			return nil
		}
		w.end = commandWindow("本周总结", now).start
		w.start = w.end.AddDate(0, 0, -7)
	}
	samples, err := readSamples(ctx, db, w, c.carIDs, false, places)
	if err != nil {
		return err
	}
	for id, drives := range samples {
		if places {
			var list []string
			seen := map[string]bool{}
			for _, d := range drives {
				if d.end.Before(w.start) || !d.end.Before(w.end) {
					continue
				}
				if label := d.destination; label != "" && !seen[label] && len(list) < 20 {
					list = append(list, label)
					seen[label] = true
				}
			}
			if len(list) > 0 {
				card.Elements = append(card.Elements, cardNote(fmt.Sprintf("车辆 #%d · 上周到访（最多 20 处）\n%s", id, strings.Join(list, "、"))))
			}
		} else {
			var best float64
			var day string
			for t := w.start; t.Before(now); t = t.AddDate(0, 0, 1) {
				var total driveTotals
				for _, d := range drives {
					total.add(d, t, minTime(now, t.AddDate(0, 0, 1)))
				}
				if total.pairedKM > 0 && (day == "" || total.pairedEnergy > best) {
					best = total.pairedEnergy
					day = t.Format(time.DateOnly)
				}
			}
			if day != "" {
				card.Elements = append(card.Elements, cardNote(fmt.Sprintf("车辆 #%d · 最近 30 天行驶净耗电最高\n%s · %.2f kWh（有能耗记录的行程）", id, day, best)))
			}
		}
	}
	if len(card.Elements) == 0 {
		card.Elements = append(card.Elements, cardNote("暂无可用记录"))
	}
	return nil
}

var shortcuts = []string{"查车况", "今日总结", "查本轮"}

func quickAction(c config, p *callback.CardActionTriggerEvent) (botCommand, bool) {
	if !c.on("quick") || p == nil || p.Event == nil {
		return botCommand{}, false
	}
	e := p.Event
	if e.Operator == nil || e.Context == nil || e.Action == nil || !c.commandChats[e.Context.OpenChatID] || !strings.HasPrefix(e.Context.OpenMessageID, "om_") {
		return botCommand{}, false
	}
	if _, ok := queryScope(c, e.Operator.OpenID); !ok {
		return botCommand{}, false
	}
	for _, name := range shortcuts {
		if e.Action.Value["query"] == name {
			return botCommand{name: name, user: e.Operator.OpenID, messageID: e.Context.OpenMessageID, token: e.Token}, true
		}
	}
	return botCommand{}, false
}

func (c config) targets(id int, kind string) []string {
	var chats []string
	if c.on("split") {
		seen := map[string]bool{}
		for line := range strings.SplitSeq(c.value("routes"), "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			a, b, _ := strings.Cut(k, "/")
			if (a == "*" || a == strconv.Itoa(id)) && (b == "*" || b == kind) && c.commandChats[v] && !seen[v] {
				chats = append(chats, v)
				seen[v] = true
			}
		}
	}
	return chats
}

func (f *feishuImages) sendGroup(ctx context.Context, chat string, key []byte, card feishuCard) error {
	if f == nil {
		return fmt.Errorf("未配置应用机器人")
	}
	content, err := json.Marshal(card)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(append([]byte(chat), key...))
	body, err := json.Marshal(map[string]string{"msg_type": "interactive", "content": string(content), "receive_id": chat, "uuid": fmt.Sprintf("%x", digest[:16])})
	if err != nil {
		return err
	}
	if err = f.ensureToken(ctx); err != nil {
		return err
	}
	var result struct{ Code *int }
	_, err = f.call(ctx, "/open-apis/im/v1/messages?receive_id_type=chat_id", "application/json", body, f.token, &result)
	if err != nil {
		return err
	}
	if result.Code == nil || *result.Code != 0 {
		f.token = ""
		return fmt.Errorf("应用机器人分群投递失败，请检查权限及群成员")
	}
	return nil
}
