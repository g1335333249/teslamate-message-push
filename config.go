package main

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const minAdminPasswordLength = 10

type config struct {
	hub   *settingsHub
	prefs *preferences

	tariff                      tariffSchedule
	chargeLevels                map[int]bool
	unplugDelay, parkingMinimum time.Duration
	commandUsers                map[string]bool
	retryTTL                    time.Duration
	outbox                      *eventOutbox
	health                      *healthMonitor

	broker            string
	username          string
	password          string
	clientID          string
	carTopic          string
	carIDs            map[int]bool
	lowBatteryPct     int
	rangeBands        rangeThresholds
	newCapacity       map[int]float64
	prices            costSettings
	arrivalBatteryPct int
	powerScale        float64
	mapStyle          mapStyle
	postgres          string
	dataDir           string
	reportZone        *time.Location
	sentryThreshold   int
	sentryCapacity    map[int]float64
	parkingDelay      time.Duration
	geofences         map[string]bool
	quiet             quietPolicy
	standbyThreshold  int
	standbyMinAge     time.Duration
	homeChargingIDs   map[int]bool
	commandChats      map[string]bool
	helpAliases       []string
	store             *usageStore
	healthDelay       time.Duration
	adminPassword     string
	healthListen      string
	healthWebhook     feishu
}

func loadFeishu() (feishu, error) {
	webhook := strings.TrimSpace(os.Getenv("FEISHU_WEBHOOK_URL"))
	endpoint, err := httpsEndpoint(webhook)
	if err != nil {
		return feishu{}, fmt.Errorf("FEISHU_WEBHOOK_URL must be a valid HTTPS URL")
	}
	destination := newFeishu(webhook, os.Getenv("FEISHU_WEBHOOK_SECRET"))
	id := strings.TrimSpace(os.Getenv("FEISHU_APP_ID"))
	secret := os.Getenv("FEISHU_APP_SECRET")
	if (id == "") != (secret == "") {
		return feishu{}, fmt.Errorf("FEISHU_APP_ID and FEISHU_APP_SECRET must be configured together")
	}
	if id != "" {
		baseURL := "https://open.feishu.cn"
		if strings.EqualFold(endpoint.Hostname(), "open.larksuite.com") {
			baseURL = "https://open.larksuite.com"
		}
		destination.images = &feishuImages{baseURL: baseURL, id: id, secret: secret, client: destination.client}
	}
	return destination, nil
}

func httpsEndpoint(raw string) (*url.URL, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return nil, fmt.Errorf("expected an HTTPS URL")
	}
	return endpoint, nil
}

func loadConfig() (config, error) { return configWith(nil) }
func configWith(values map[string]string) (config, error) {
	cfg := config{
		broker:          strings.TrimSpace(os.Getenv("MQTT_BROKER")),
		username:        os.Getenv("MQTT_USERNAME"),
		password:        os.Getenv("MQTT_PASSWORD"),
		clientID:        strings.TrimSpace(os.Getenv("MQTT_CLIENT_ID")),
		carTopic:        "teslamate/cars/",
		lowBatteryPct:   20,
		powerScale:      1,
		postgres:        strings.TrimSpace(os.Getenv("TESLAMATE_DATABASE_URL")),
		dataDir:         strings.TrimSpace(os.Getenv("DATA_DIR")),
		sentryThreshold: 2,
		parkingDelay:    5 * time.Minute,
	}
	if cfg.dataDir == "" {
		cfg.dataDir = "data"
	}
	zone := strings.TrimSpace(os.Getenv("REPORT_TIMEZONE"))
	if zone == "" {
		zone = "Asia/Shanghai"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return config{}, fmt.Errorf("REPORT_TIMEZONE must be a valid IANA time zone")
	}
	cfg.reportZone = location
	if raw := strings.TrimSpace(values["SENTRY_DRAIN_PERCENT"]); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			return config{}, fmt.Errorf("SENTRY_DRAIN_PERCENT must be an integer from 1 to 100")
		}
		cfg.sentryThreshold = value
	}
	for name, dest := range map[string]*map[int]float64{"SENTRY_BATTERY_KWH": &cfg.sentryCapacity, "BATTERY_NEW_KWH": &cfg.newCapacity} {
		if raw := strings.TrimSpace(values[name]); raw != "" {
			*dest = make(map[int]float64)
			for entry := range strings.SplitSeq(raw, ",") {
				idRaw, capacityRaw, _ := strings.Cut(entry, ":")
				id, idErr := strconv.Atoi(strings.TrimSpace(idRaw))
				capacity, capacityErr := strconv.ParseFloat(strings.TrimSpace(capacityRaw), 64)
				if idErr != nil || id <= 0 || capacityErr != nil || math.IsNaN(capacity) || math.IsInf(capacity, 0) || capacity <= 0 {
					return config{}, fmt.Errorf("%s must contain car ID and positive usable capacity pairs, such as 1:60,2:75", name)
				}
				(*dest)[id] = capacity
			}
		}
	}
	for name, dest := range map[string]*float64{"ELECTRICITY_PRICE_PER_KWH": &cfg.prices.electric, "FUEL_L_PER_100KM": &cfg.prices.liters, "FUEL_PRICE_PER_L": &cfg.prices.fuel} {
		if raw := strings.TrimSpace(values[name]); raw != "" {
			value, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return config{}, fmt.Errorf("%s must be a nonnegative number", name)
			}
			*dest = value
		}
	}

	style, err := loadMapStyle(values)
	if err != nil {
		return config{}, err
	}
	cfg.mapStyle = style
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MQTT_POWER_UNIT"))) {
	case "", "kw":
	case "w":
		cfg.powerScale = 0.001
	default:
		return config{}, fmt.Errorf("MQTT_POWER_UNIT must be kw or w")
	}
	if cfg.broker == "" {
		cfg.broker = "tcp://localhost:1883"
	}
	brokerURL, err := url.Parse(cfg.broker)
	if err != nil || brokerURL.Hostname() == "" || brokerURL.User != nil ||
		(brokerURL.Scheme != "tcp" && brokerURL.Scheme != "ssl") ||
		brokerURL.Path != "" || brokerURL.RawQuery != "" || brokerURL.Fragment != "" {
		return config{}, fmt.Errorf("MQTT_BROKER must be a tcp:// or ssl:// broker URL; configure credentials separately")
	}
	if port, err := strconv.Atoi(brokerURL.Port()); err != nil || port < 1 || port > 65535 {
		return config{}, fmt.Errorf("MQTT_BROKER must include a valid port")
	}
	if ns := strings.TrimSpace(os.Getenv("MQTT_NAMESPACE")); ns != "" {
		if strings.ContainsAny(ns, "+#\x00") || strings.HasPrefix(ns, "/") || strings.HasSuffix(ns, "/") || strings.Contains(ns, "//") {
			return config{}, fmt.Errorf("invalid MQTT_NAMESPACE")
		}
		cfg.carTopic = "teslamate/" + ns + "/cars/"
	}
	if raw := strings.TrimSpace(values["LOW_BATTERY_PERCENT"]); raw != "" {
		percent, err := strconv.Atoi(raw)
		if err != nil || percent < 1 || percent > 99 {
			return config{}, fmt.Errorf("LOW_BATTERY_PERCENT must be an integer from 1 to 99")
		}
		cfg.lowBatteryPct = percent
	}
	cfg.arrivalBatteryPct, err = integerValue(values["NAVIGATION_LOW_BATTERY_PERCENT"], "NAVIGATION_LOW_BATTERY_PERCENT", 10, 0, 99)
	if err != nil {
		return config{}, err
	}
	cfg.rangeBands, err = parseRangeThresholds(values["RANGE_ACHIEVEMENT_THRESHOLDS"])
	if err != nil {
		return config{}, err
	}
	cfg.carIDs, err = idList(os.Getenv("CAR_IDS"), "CAR_IDS")
	if err != nil {
		return config{}, err
	}
	cfg.homeChargingIDs, err = idList(values["HOME_CHARGE_GEOFENCE_IDS"], "HOME_CHARGE_GEOFENCE_IDS")
	if err != nil {
		return config{}, err
	}
	if raw := strings.TrimSpace(values["PARKING_ALERT_DELAY_MINUTES"]); raw != "" {
		minutes, err := strconv.Atoi(raw)
		if err != nil || minutes < 1 || minutes > 120 {
			return config{}, fmt.Errorf("PARKING_ALERT_DELAY_MINUTES must be an integer from 1 to 120")
		}
		cfg.parkingDelay = time.Duration(minutes) * time.Minute
	}
	if raw := strings.TrimSpace(values["GEOFENCE_NAMES"]); raw != "" {
		cfg.geofences = make(map[string]bool)
		for name := range strings.SplitSeq(raw, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				return config{}, fmt.Errorf("GEOFENCE_NAMES must contain comma-separated, nonempty TeslaMate geofence names")
			}
			cfg.geofences[name] = true
		}
	}
	cfg.quiet, err = loadQuietPolicy(values)
	if err != nil {
		return config{}, err
	}
	cfg.standbyThreshold, err = integerValue(values["STANDBY_DRAIN_PERCENT"], "STANDBY_DRAIN_PERCENT", 4, 1, 100)
	if err != nil {
		return config{}, err
	}
	hours, err := integerValue(values["STANDBY_MIN_HOURS"], "STANDBY_MIN_HOURS", 6, 1, 168)
	if err != nil {
		return config{}, err
	}
	cfg.standbyMinAge = time.Duration(hours) * time.Hour
	minutes, err := integerValue(values["HEALTH_ALERT_AFTER_MINUTES"], "HEALTH_ALERT_AFTER_MINUTES", 5, 0, 120)
	if err != nil {
		return config{}, err
	}
	cfg.healthDelay = time.Duration(minutes) * time.Minute
	cfg.healthListen = strings.TrimSpace(os.Getenv("HEALTH_LISTEN"))
	cfg.adminPassword = strings.TrimSpace(os.Getenv("ADMIN_PASSWORD"))
	if cfg.adminPassword != "" {
		if len([]rune(cfg.adminPassword)) < minAdminPasswordLength {
			return cfg, fmt.Errorf("ADMIN_PASSWORD must be at least %d characters", minAdminPasswordLength)
		}
		if cfg.healthListen == "" {
			cfg.healthListen = "127.0.0.1:8090"
		}
	}
	if raw := strings.TrimSpace(os.Getenv("TRIP_MAP_PUBLIC_URL")); raw != "" {
		publicURL, err := parseTripMapPublicURL(raw)
		if err != nil {
			return config{}, err
		}
		cfg.mapStyle.pages = &tripMapPages{publicURL: publicURL, tileURL: style.tileURL, tileAttribution: style.attribution, tileMaxZoom: style.tileMaxZoom}
		jsKey := strings.TrimSpace(os.Getenv("AMAP_JS_API_KEY"))
		jsCode := strings.TrimSpace(os.Getenv("AMAP_JS_SECURITY_CODE"))
		if (jsKey == "") != (jsCode == "") {
			return config{}, fmt.Errorf("AMAP_JS_API_KEY and AMAP_JS_SECURITY_CODE must be configured together")
		}
		if jsKey != "" {
			cfg.mapStyle.pages.amap = &browserAMap{key: jsKey, securityCode: jsCode}
		}
		if cfg.healthListen == "" {
			cfg.healthListen = "127.0.0.1:8090"
		}
	}
	if webhook := strings.TrimSpace(os.Getenv("HEALTH_FEISHU_WEBHOOK_URL")); webhook != "" {
		if _, err := httpsEndpoint(webhook); err != nil {
			return config{}, fmt.Errorf("HEALTH_FEISHU_WEBHOOK_URL must be a valid HTTPS URL")
		}
		cfg.healthWebhook = newFeishu(webhook, os.Getenv("HEALTH_FEISHU_WEBHOOK_SECRET"))
	}
	if raw := strings.TrimSpace(os.Getenv("FEISHU_COMMAND_CHAT_IDS")); raw != "" {
		cfg.commandChats = make(map[string]bool)
		for id := range strings.SplitSeq(raw, ",") {
			id = strings.TrimSpace(id)
			if !strings.HasPrefix(id, "oc_") || len(id) < 4 || strings.ContainsAny(id, " \t\n\r") {
				return config{}, fmt.Errorf("FEISHU_COMMAND_CHAT_IDS must contain comma-separated chat IDs beginning with oc_")
			}
			cfg.commandChats[id] = true
		}
	}
	for entry := range strings.SplitSeq(values["FEISHU_COMMAND_HELP_ALIASES"], ",") {
		raw := strings.TrimSpace(entry)
		if raw == "" {
			continue
		}
		alias := strings.TrimPrefix(raw, "/")
		if alias == "" || strings.IndexFunc(alias, unicode.IsSpace) >= 0 || isVehicleCommand(alias) ||
			strings.HasPrefix(alias, "@") || strings.HasPrefix(alias, "/") {
			return config{}, fmt.Errorf("FEISHU_COMMAND_HELP_ALIASES must contain single-word aliases that do not conflict with vehicle commands: %q", raw)
		}
		if alias != botHelpCommand && alias != botHelpAlias && !slices.Contains(cfg.helpAliases, alias) {
			cfg.helpAliases = append(cfg.helpAliases, alias)
		}
	}
	if raw := strings.TrimSpace(os.Getenv("FEISHU_COMMAND_USER_IDS")); raw != "" {
		cfg.commandUsers = map[string]bool{}
		for id := range strings.SplitSeq(raw, ",") {
			id = strings.TrimSpace(id)
			if !strings.HasPrefix(id, "ou_") || len(id) < 4 || strings.ContainsAny(id, " \t\r\n") {
				return config{}, fmt.Errorf("invalid FEISHU_COMMAND_USER_IDS open_id")
			}
			cfg.commandUsers[id] = true
		}
	}
	hours, err = integerValue(values["TRIP_MAP_TTL_HOURS"], "TRIP_MAP_TTL_HOURS", 168, 1, 720)
	if err != nil {
		return config{}, err
	}
	if cfg.mapStyle.pages != nil {
		cfg.mapStyle.pages.ttl = time.Duration(hours) * time.Hour
	}
	hours, err = integerValue(values["NOTIFICATION_TTL_HOURS"], "NOTIFICATION_TTL_HOURS", 24, 1, 720)
	if err != nil {
		return config{}, err
	}
	cfg.retryTTL = time.Duration(hours) * time.Hour
	cfg.tariff, err = parseTariff(values["HOME_CHARGE_TARIFF"])
	if err != nil {
		return config{}, err
	}
	cfg.chargeLevels, err = idList(values["CHARGE_NOTIFY_LEVELS"], "CHARGE_NOTIFY_LEVELS")
	if err != nil {
		return config{}, err
	}
	for n := range cfg.chargeLevels {
		if n > 100 {
			return config{}, fmt.Errorf("CHARGE_NOTIFY_LEVELS must be 1..100")
		}
	}
	minutes, err = integerValue(values["CHARGE_UNPLUG_MINUTES"], "CHARGE_UNPLUG_MINUTES", 0, 0, 1440)
	if err != nil {
		return config{}, err
	}
	cfg.unplugDelay = time.Duration(minutes) * time.Minute
	minutes, err = integerValue(values["PARKING_SUMMARY_MINUTES"], "PARKING_SUMMARY_MINUTES", 60, 0, 10080)
	if err != nil {
		return config{}, err
	}
	cfg.parkingMinimum = time.Duration(minutes) * time.Minute
	return cfg, nil
}

func idList(input, key string) (map[int]bool, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return nil, nil
	}
	ids := make(map[int]bool)
	for value := range strings.SplitSeq(raw, ",") {
		id, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || id <= 0 || id > math.MaxInt32 {
			return nil, fmt.Errorf("%s must contain comma-separated positive integer IDs", key)
		}
		ids[id] = true
	}
	return ids, nil
}

func integerValue(input, key string, fallback, minimum, maximum int) (int, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", key, minimum, maximum)
	}
	return value, nil
}

func (cfg config) eventEnabled(kind string) bool {
	if cfg.prefs != nil {
		return cfg.prefs.Flags[kind]
	}
	return true
}

func loadMapStyle(values map[string]string) (mapStyle, error) {
	style := mapStyle{
		tileURL:     strings.TrimSpace(os.Getenv("TRIP_MAP_TILE_URL")),
		attribution: strings.TrimSpace(os.Getenv("TRIP_MAP_ATTRIBUTION")),
		lowWhKM:     150, highWhKM: 220,
	}
	if key := strings.TrimSpace(os.Getenv("AMAP_WEB_API_KEY")); key != "" {
		style.amap = &amapClient{baseURL: amapBaseURL, key: key}
	}
	tileMaxZoom, err := integerValue(os.Getenv("TRIP_MAP_TILE_MAX_ZOOM"), "TRIP_MAP_TILE_MAX_ZOOM", 19, 1, 22)
	if err != nil {
		return mapStyle{}, err
	}
	style.tileMaxZoom = tileMaxZoom
	if style.tileURL != "" {
		replace := strings.NewReplacer("{z}", "0", "{x}", "0", "{y}", "0")
		parsed, err := url.Parse(replace.Replace(style.tileURL))
		if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") ||
			!strings.Contains(style.tileURL, "{z}") || !strings.Contains(style.tileURL, "{x}") || !strings.Contains(style.tileURL, "{y}") {
			return mapStyle{}, fmt.Errorf("TRIP_MAP_TILE_URL must be an HTTP(S) XYZ template with {z}, {x}, and {y}")
		}
		if style.attribution == "" {
			return mapStyle{}, fmt.Errorf("set TRIP_MAP_ATTRIBUTION to the tile provider's attribution")
		}
	}
	for _, threshold := range []struct {
		name  string
		value *float64
	}{{"TRIP_ENERGY_LOW_WH_KM", &style.lowWhKM}, {"TRIP_ENERGY_HIGH_WH_KM", &style.highWhKM}} {
		if raw := strings.TrimSpace(values[threshold.name]); raw != "" {
			value, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsInf(value, 0) || math.IsNaN(value) || value <= 0 {
				return mapStyle{}, fmt.Errorf("%s must be a finite positive number", threshold.name)
			}
			*threshold.value = value
		}
	}
	if style.lowWhKM >= style.highWhKM {
		return mapStyle{}, fmt.Errorf("TRIP_ENERGY_LOW_WH_KM must be below TRIP_ENERGY_HIGH_WH_KM")
	}
	return style, nil
}
