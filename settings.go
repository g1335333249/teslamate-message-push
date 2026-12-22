package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
)

var settingsBucket = []byte("settings_v1")
var extrasBucket = []byte("records_v1")
var prefsKey = []byte("preferences")

type preferences struct {
	Revision int
	Flags    map[string]bool
	Values   map[string]string
}

type control struct {
	Group, Key, Default, Label string
	Switch                     bool
}

const fieldList = `推送与权限|FEISHU_COMMAND_HELP_ALIASES||指令别名，例如 菜单,帮助
推送与权限|NOTIFICATION_TTL_HOURS|24|自动重试期限（小时）
推送与权限|QUIET_HOURS||全局免打扰，例如 23:00-07:00
推送与权限|QUIET_HOURS_BY_CAR||分车免打扰，例如 1=23:00-07:00,2=off
推送与权限|QUIET_MODE|digest|免打扰方式 digest 汇总，mute 静默
车辆提醒|LOW_BATTERY_PERCENT|20|低电量（%）
车辆提醒|NAVIGATION_LOW_BATTERY_PERCENT|10|预计到达低电量（%）
车辆提醒|PARKING_ALERT_DELAY_MINUTES|5|车门未关等提醒延迟（分钟）
车辆提醒|PARKING_SUMMARY_MINUTES|60|停车总结最短时间（分钟）
车辆提醒|GEOFENCE_NAMES||进出提醒的围栏名称，逗号分隔
车辆提醒|CHARGE_NOTIFY_LEVELS|80,90,100|充电提醒电量（%），逗号分隔
车辆提醒|CHARGE_UNPLUG_MINUTES|30|未拔枪延迟（分钟）
车辆提醒|SENTRY_DRAIN_PERCENT|2|哨兵掉电（%）
车辆提醒|STANDBY_DRAIN_PERCENT|4|待机掉电（%）
车辆提醒|STANDBY_MIN_HOURS|6|待机观测时间（小时）
能耗和费用|RANGE_ACHIEVEMENT_THRESHOLDS|70,80,90,100|续航达成率四档分界（%）
能耗和费用|BATTERY_NEW_KWH||新车容量，留空自动估算，例如 1:60
能耗和费用|SENTRY_BATTERY_KWH||停车估算容量，例如 1:60
能耗和费用|ELECTRICITY_PRICE_PER_KWH||电费估算单价（元/kWh）
能耗和费用|FUEL_L_PER_100KM||对比油耗（L/100km）
能耗和费用|FUEL_PRICE_PER_L||油价（元/L）
能耗和费用|HOME_CHARGE_GEOFENCE_IDS||家充围栏 ID，逗号分隔
能耗和费用|HOME_CHARGE_TARIFF||家充分时电价，例如 00:00=0.31,08:00=0.65
地图与分享|TRIP_MAP_TTL_HOURS|168|地图链接有效期（小时）
地图与分享|TRIP_ENERGY_LOW_WH_KM|150|低能耗分界（Wh/km）
地图与分享|TRIP_ENERGY_HIGH_WH_KM|220|高能耗分界（Wh/km）
运维|HEALTH_ALERT_AFTER_MINUTES|5|健康告警延迟（分钟）
异常监测|dropHour|3|一小时异常掉电（%）
异常监测|sentryRatio|2|哨兵相对历史掉电倍数
异常监测|awakeMinutes|60|持续在线（分钟）
异常监测|tireDelta|0.2|单轮相对下降（bar）
异常监测|energyRatio|1.3|同路线能耗倍数
异常监测|plugMinutes|20|家充未启动（分钟）
异常监测|lossDelta|8|充电损耗增加（%）
异常监测|moveMeters|300|停车位移（米）
异常监测|staleMinutes|5|行驶数据停止更新（分钟）
能耗和费用|mergeMinutes|90|旅程中途停留上限（分钟）
地图与分享|privateZones||隐私区域 WGS84 纬度,经度,半径米，多组用分号
推送与权限|routes||额外分群，每行 车辆ID/事件=群ID，可用 * 匹配
推送与权限|access||分车权限，每行 open_id=车辆ID,车辆ID，配置后未列用户拒绝
运维|keepDays|90|历史记录保留天数`
const toggleList = `移动端|mobile|1|行迹动态车况与行程详情
能耗和费用|chargePlaces|1|充电地点（围栏、地址及高德补查）
移动端|addressCache|0|持久保存行程及充电地址 90 天（关闭后停止读写）
移动端|batteryLab|1|电池健康与充电分析
移动端|parkingAid|1|停车照片、车位和计费
移动端|personalSync|0|允许按车同步个人资料与收藏
移动端|activityPush|0|后台更新实时活动（需 Apple 推送）
移动端|recordsMobile|1|行迹用车纪录与统计
移动端|recurring|1|周期费用自动入账
移动端|billNotice|0|周期费用入账提醒
移动端|applePush|0|向已登记的 Apple 设备发送车辆通知
推送与权限|commands|1|飞书群指令
推送与权限|quick|0|指令卡片快捷查询（需飞书卡片回调）
推送与权限|natural|1|自然语言与日期范围
推送与权限|quiet|1|免打扰
推送与权限|split|0|按车和事件额外分群推送
推送与权限|roles|0|按用户限制可查询车辆
推送与权限|daily|1|每日总结
推送与权限|weekly|1|每周总结
推送与权限|monthly|1|每月总结
推送与权限|yearly|1|年度总结
推送与权限|poster|0|月报图片海报
推送与权限|memory|0|年度回忆海报
数据中心|calendar|1|行程日历
数据中心|batteryCharts|1|电池趋势图
数据中心|parkingTimeline|1|记录并显示停车时间轴
数据中心|energyCharts|1|能耗分析图
数据中心|chargeCharts|1|充电明细功率曲线
用车分析|cycle|0|插枪时推送本轮续航报告
用车分析|flows|1|电量去向分析
用车分析|forecast|1|城市和高速续航预测
用车分析|temperature|1|气温与能耗
用车分析|speedBands|1|车速区间能耗
用车分析|journeys|1|合并长途旅程
用车分析|commuting|1|通勤成本分析
用车分析|yearCompare|1|同比与季度对比
异常监测|rapidDrop|0|停车一小时异常掉电
异常监测|sentryRate|0|哨兵耗电速度异常
异常监测|awake|0|停车长时间未休眠
异常监测|tireTrend|0|单轮胎压持续下降
异常监测|routeSpike|0|同路线能耗异常
异常监测|homePlug|0|家充未按预期启动
异常监测|lossSpike|0|充电损耗异常
异常监测|moved|0|停车位置变化
异常监测|stalled|0|行驶采集停滞
能耗和费用|ledger|1|用车账本与费用补录
能耗和费用|tariff|1|家充分时计价
能耗和费用|bestTime|1|低价充电时段建议
能耗和费用|chargeETA|1|按历史充电曲线预测完成时间
能耗和费用|stations|1|充电站收藏与统计
能耗和费用|savings|1|家充节省金额
能耗和费用|totalCost|1|综合百公里与累计成本
地图与分享|maps|1|交互地图
地图与分享|heat|1|行程热力图
地图与分享|footprint|1|城市足迹
地图与分享|overlay|1|历史路线叠加
地图与分享|hotspots|1|能耗与回收标记
地图与分享|tracks|0|轨迹文件导出
地图与分享|navigate|1|导航到停车位置
地图与分享|privacy|0|隐藏隐私区域及精确地点
运维|health|1|服务健康告警
运维|updates|0|GitHub 新版本提醒
运维|backup|1|更新前备份
运维|rollback|1|启动失败回退镜像
运维|clean|0|清理过期地图与旧日志
运维|recover|0|补发中断期间完成的行程与充电
运维|apiStats|1|高德请求量及失败统计
运维|dbStats|1|数据库查询耗时监测
运维|audit|1|后台登录及修改记录
运维|csv|1|管理页 CSV 导出`

var controls = func() []control {
	var list []control
	var keys []string
	for key := range eventTitles {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		d := "1"
		if key == chargeLevel || key == unplugReminder || key == geofenceChange {
			d = "0"
		}
		list = append(list, control{"车辆提醒", key, d, eventTitles[key], true})
	}
	for i, raw := range []string{toggleList, fieldList} {
		for _, line := range strings.Split(raw, "\n") {
			p := strings.Split(line, "|")
			list = append(list, control{p[0], p[1], p[2], p[3], i == 0})
		}
	}
	return list
}()

var fallbackPrefs = defaults()

func featureFlags(c config) map[string]bool {
	if c.prefs == nil {
		return defaults().Flags
	}
	return c.prefs.Flags
}

func defaults() preferences {
	p := preferences{Flags: map[string]bool{}, Values: map[string]string{}}
	for _, f := range controls {
		if f.Switch {
			p.Flags[f.Key] = f.Default == "1"
		} else {
			p.Values[f.Key] = f.Default
		}
	}
	return p
}

func migrateSettings(src map[string]string) (preferences, error) {
	p := defaults()
	for k := range p.Values {
		if k == strings.ToUpper(k) && strings.TrimSpace(src[k]) != "" {
			p.Values[k] = strings.TrimSpace(src[k])
		}
	}
	if raw := strings.TrimSpace(src["EVENTS"]); raw != "" {
		for key := range eventTitles {
			p.Flags[key] = false
		}
		for v := range strings.SplitSeq(raw, ",") {
			v = strings.TrimSpace(v)
			if eventTitles[v] == "" {
				return p, fmt.Errorf("未知事件 %q", v)
			}
			p.Flags[v] = true
		}
	}
	for k, flag := range map[string]string{"GEOFENCE_NAMES": geofenceChange, "CHARGE_NOTIFY_LEVELS": chargeLevel, "CHARGE_UNPLUG_MINUTES": unplugReminder, "PARKING_SUMMARY_MINUTES": parkingSummary, "HEALTH_ALERT_AFTER_MINUTES": "health", "NAVIGATION_LOW_BATTERY_PERCENT": navigationLowBattery} {
		v := strings.TrimSpace(src[k])
		if v == "0" && flag != geofenceChange || v == "" && (flag == geofenceChange || flag == chargeLevel || flag == unplugReminder) {
			p.Flags[flag] = false
			p.Values[k] = defaults().Values[k]
		} else if strings.TrimSpace(src["EVENTS"]) == "" && v != "" {
			p.Flags[flag] = true
		}
	}
	return p, nil
}

type settingsHub struct {
	mu     sync.Mutex
	latest atomic.Pointer[config]
	base   config
}

func (c config) current() config {
	if c.hub != nil {
		if v := c.hub.latest.Load(); v != nil {
			return *v
		}
	}
	return c
}

func (c config) on(k string) bool {
	if c.prefs == nil {
		return fallbackPrefs.Flags[k]
	}
	return c.prefs.Flags[k]
}

func (c config) value(k string) string {
	if c.prefs == nil {
		return fallbackPrefs.Values[k]
	}
	return c.prefs.Values[k]
}

func (c config) number(k string) float64 { n, _ := strconv.ParseFloat(c.value(k), 64); return n }

func (c config) minutes(k string) time.Duration {
	return time.Duration(c.number(k) * float64(time.Minute))
}

func (c config) enabled(k string) bool {
	if eventTitles[k] != "" {
		return c.eventEnabled(k)
	}
	return c.on(k)
}

func labelFor(k string) string {
	for _, v := range controls {
		if v.Key == k {
			return v.Label
		}
	}
	return k
}

func (h *settingsHub) compile(p preferences) (config, error) {
	empty := config{}
	d := defaults()
	if len(p.Flags) != len(d.Flags) || len(p.Values) != len(d.Values) {
		return empty, fmt.Errorf("设置版本不匹配，请刷新")
	}
	for k := range d.Flags {
		if _, ok := p.Flags[k]; !ok {
			return empty, fmt.Errorf("缺失 %s", k)
		}
	}
	for k := range d.Values {
		v, ok := p.Values[k]
		if !ok || len(v) > 4096 {
			return empty, fmt.Errorf("检查 %s", k)
		}
		p.Values[k] = strings.TrimSpace(v)
		if p.Values[k] == "" {
			p.Values[k] = d.Values[k]
		}
	}
	for _, f := range controls {
		if f.Switch || f.Default == "" || f.Key == strings.ToUpper(f.Key) {
			continue
		}
		n, e := strconv.ParseFloat(p.Values[f.Key], 64)
		if e != nil || !(n > 0 && n <= 100000) || f.Key == "keepDays" && (n < 1 || n != float64(int(n))) {
			return empty, fmt.Errorf("%s 需要有效正数", f.Label)
		}
	}
	for key, required := range map[string]string{geofenceChange: "GEOFENCE_NAMES", "roles": "access", "split": "routes", "privacy": "privateZones", chargeLevel: "CHARGE_NOTIFY_LEVELS", parkingSummary: "PARKING_SUMMARY_MINUTES", unplugReminder: "CHARGE_UNPLUG_MINUTES", "health": "HEALTH_ALERT_AFTER_MINUTES", navigationLowBattery: "NAVIGATION_LOW_BATTERY_PERCENT"} {
		if p.Flags[key] && (p.Values[required] == "" || p.Values[required] == "0" && key != geofenceChange) {
			return empty, fmt.Errorf("%s 需要设置 %s", labelFor(key), labelFor(required))
		}
	}
	v, err := configWith(p.Values)
	if err != nil {
		return empty, err
	}
	v.prefs = &p
	v.mapStyle.private = p.Flags["privacy"]
	if v.mapStyle.private {
		v.mapStyle.amap = nil
	}
	v.hub = h
	v.store = h.base.store
	v.health = h.base.health
	v.outbox = h.base.outbox
	v.mapStyle.pages = h.base.mapStyle.pages
	if !v.on("quiet") {
		v.quiet = quietPolicy{}
	}
	if !v.on("tariff") {
		v.tariff = nil
	}
	if !v.on("maps") {
		v.mapStyle.pages = nil
	}
	if !v.on("health") {
		v.healthDelay = 0
	}
	if !v.eventEnabled(chargeLevel) {
		v.chargeLevels = nil
	}
	if !v.eventEnabled(unplugReminder) {
		v.unplugDelay = 0
	}
	if !v.eventEnabled(parkingSummary) {
		v.parkingMinimum = 0
	}
	if err = v.validateRules(); err != nil {
		return empty, err
	}
	return v, nil
}

func newHub(base config) (*settingsHub, error) {
	h := &settingsHub{base: base}
	p := defaults()
	err := base.store.db.View(func(tx *bolt.Tx) error {
		if raw := tx.Bucket(settingsBucket).Get(prefsKey); raw != nil {
			return json.Unmarshal(raw, &p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	v, err := h.compile(p)
	if err != nil {
		return nil, err
	}
	h.latest.Store(&v)
	if pages := base.mapStyle.pages; pages != nil {
		pages.hub = h
	}
	return h, nil
}

func (h *settingsHub) save(p preferences) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	prev := h.latest.Load()
	if prev != nil && p.Revision != prev.prefs.Revision {
		return fmt.Errorf("设置已被其他页面更新，请刷新")
	}
	p.Flags = maps.Clone(p.Flags)
	p.Values = maps.Clone(p.Values)
	p.Revision++
	v, err := h.compile(p)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	err = h.base.store.db.Update(func(tx *bolt.Tx) error {
		if h.base.outbox != nil && prev != nil && v.on("recover") != prev.on("recover") {
			if e := tx.Bucket(extrasBucket).Put(h.base.outbox.cursorKey(), []byte(strconv.FormatInt(time.Now().Unix(), 10))); e != nil {
				return e
			}
		}
		return tx.Bucket(settingsBucket).Put(prefsKey, raw)
	})
	if err == nil {
		h.latest.Store(&v)
	}
	return err
}

func (a *adminServer) settingsAPI(w http.ResponseWriter, r *http.Request) {
	h := a.cfg.hub
	if h == nil {
		http.Error(w, "设置不可用", 503)
		return
	}
	if r.Method == "POST" {
		var p preferences
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&p) != nil {
			http.Error(w, "设置格式错误", 400)
			return
		}
		if err := h.save(p); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		a.cfg.current().audit(r, "保存功能设置")
	}
	json.NewEncoder(w).Encode(map[string]any{"fields": controls, "settings": h.latest.Load().prefs, "database": a.db != nil, "maps": h.base.mapStyle.pages != nil, "chats": len(h.base.commandChats) > 0})
}

type privacyZone struct {
	center coordinate
	meters float64
}

func (c config) zones() ([]privacyZone, error) {
	var zones []privacyZone
	for line := range strings.SplitSeq(c.value("privateZones"), ";") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Split(line, ",")
		var n [3]float64
		if len(parts) != 3 {
			return nil, fmt.Errorf("隐私区域格式应为 纬度,经度,半径米")
		}
		for i, s := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return nil, fmt.Errorf("隐私区域数字无效")
			}
			n[i] = v
		}
		if !(n[0] >= -90 && n[0] <= 90 && n[1] >= -180 && n[1] <= 180 && n[2] >= 10 && n[2] <= 100000) {
			return nil, fmt.Errorf("坐标或半径超出范围")
		}
		zones = append(zones, privacyZone{coordinate{n[0], n[1]}, n[2]})
	}
	if c.on("privacy") && len(zones) == 0 {
		return nil, fmt.Errorf("请设置隐私区域")
	}
	return zones, nil
}

func (c config) validateRules() error {
	if _, e := c.zones(); e != nil {
		return e
	}
	for _, key := range []string{"access", "routes"} {
		seen := map[string]bool{}
		for line := range strings.SplitSeq(c.value(key), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			if seen[k] {
				return fmt.Errorf("%s 存在重复规则", labelFor(key))
			}
			seen[k] = true
			if key == "access" {
				ids, err := idList(v, "车辆范围")
				if err != nil || len(ids) == 0 || !strings.HasPrefix(k, "ou_") {
					return fmt.Errorf("权限格式为 ou_xxx=1,2")
				}
				for id := range ids {
					if len(c.carIDs) > 0 && !c.carIDs[id] {
						return fmt.Errorf("车辆超出允许范围")
					}
				}
			} else {
				car, kind, _ := strings.Cut(k, "/")
				id, _ := strconv.Atoi(car)
				if (car != "*" && (id <= 0 || len(c.carIDs) > 0 && !c.carIDs[id])) || kind != "*" && eventTitles[kind] == "" || !c.commandChats[v] {
					return fmt.Errorf("规则应为 1/drive_end=oc_xxx，目标群须在群白名单内")
				}
			}
		}
	}
	return nil
}
