package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func main() {
	testFeishu := flag.Bool("test-feishu", false, "send a connection test card to the configured Feishu group")
	testTripCard := flag.Bool("test-trip-card", false, "send a sample route map card to the configured Feishu group")
	testReportCard := flag.Bool("test-report-card", false, "send a sample usage report card to the configured Feishu group")
	testSentryCard := flag.Bool("test-sentry-card", false, "send a sample Sentry drain card to the configured Feishu group")
	healthCheck := flag.Bool("healthcheck", false, "check the running service health endpoint")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *healthCheck {
		if err := checkHealth(ctx, strings.TrimSpace(os.Getenv("HEALTH_LISTEN"))); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	if err := start(ctx, *testFeishu, *testTripCard, *testReportCard, *testSentryCard); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func start(ctx context.Context, testFeishu, testTripCard, testReportCard, testSentryCard bool) error {
	destination, err := loadFeishu()
	if err != nil {
		return err
	}
	if testReportCard {
		zone, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			return err
		}
		if err := destination.sendCard(ctx, sampleUsageReport(time.Now().In(zone))); err != nil {
			return err
		}
		log.Print("Feishu accepted the sample usage report card")
		return nil
	}
	if testTripCard {
		if destination.images == nil {
			return fmt.Errorf("--test-trip-card requires FEISHU_APP_ID and FEISHU_APP_SECRET")
		}
		style, err := loadMapStyle()
		if err != nil {
			return err
		}
		if err := destination.sendTrip(ctx, sampleTripEvent(time.Now(), style), style, true); err != nil {
			return err
		}
		log.Print("Feishu accepted the sample route card")
		return nil
	}
	if testFeishu {
		if err := destination.sendCard(ctx, connectionTestCard()); err != nil {
			return err
		}
		log.Print("Feishu accepted the connection test card")
		return nil
	}
	if testSentryCard {
		if err := destination.sendCard(ctx, sampleSentryCard()); err != nil {
			return err
		}
		log.Print("Feishu accepted the sample Sentry card")
		return nil
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	return run(ctx, cfg, destination)
}

func run(ctx context.Context, cfg config, destination feishu) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if cfg.reportZone == nil {
		cfg.reportZone = time.Local
	}
	if len(cfg.commandChats) > 0 && destination.images == nil {
		return fmt.Errorf("FEISHU_COMMAND_CHAT_IDS requires FEISHU_APP_ID and FEISHU_APP_SECRET")
	}
	health := &healthMonitor{delay: cfg.healthDelay, items: make(map[string]healthFault)}
	health.observe(healthMQTT, false, time.Now())
	var background sync.WaitGroup
	var trackerMu sync.Mutex
	reportsEnabled := cfg.postgres != ""
	commands := len(cfg.commandChats) > 0 || cfg.adminPassword != ""
	sentryEnabled := cfg.eventEnabled(sentryEnergy)
	standbyEnabled := cfg.eventEnabled(standbyDrain)
	parkingReports := cfg.eventEnabled(parkingSummary) && cfg.parkingMinimum > 0
	trackSentry := reportsEnabled || sentryEnabled || commands || parkingReports
	trackStandby := reportsEnabled || standbyEnabled || commands || parkingReports
	store, err := openUsageStore(cfg.dataDir)
	if err != nil {
		return fmt.Errorf("open local usage database: %w", err)
	}
	cfg.store = store
	if cfg.mapStyle.pages != nil {
		cfg.mapStyle.pages.store = store
		cfg.mapStyle.pages.zone = cfg.reportZone
	}
	var db *sql.DB
	defer func() {
		cancel()
		background.Wait()
		if db != nil {
			db.Close()
		}
		if store != nil {
			trackerMu.Lock()
			defer trackerMu.Unlock()
			store.db.Close()
		}
	}()
	if reportsEnabled {
		var err error
		db, err = openTeslaMateDB(cfg.postgres)
		if err != nil {
			return err
		}
		health.observe(healthDB, false, time.Now())
	}
	if cfg.mapStyle.pages != nil {
		cfg.mapStyle.pages.historyDB = db
		cfg.mapStyle.pages.carIDs = cfg.carIDs
		cfg.mapStyle.pages.style = cfg.mapStyle
	}
	if db != nil || cfg.healthDelay > 0 {
		healthDestination := cfg.healthWebhook
		if healthDestination.webhook == "" {
			healthDestination = destination
		}
		background.Add(1)
		go func() {
			defer background.Done()
			runHealthMonitor(ctx, health, db, healthDestination, cfg.reportZone)
		}()
	}
	if reportsEnabled || cfg.quiet.digestEnabled() {
		activated, err := store.activateReports(cfg.reportZone.String(), midnight(time.Now().In(cfg.reportZone)))
		if err != nil {
			return fmt.Errorf("initialize usage reports: %w", err)
		}
		background.Add(1)
		go func() {
			defer background.Done()
			runUsageReports(ctx, cfg, store, db, destination, activated, health)
		}()
		log.Printf("usage reports scheduled at 10:00 in %s", cfg.reportZone)
	}
	outbox := newEventOutbox(store, destination.webhook)
	cfg.outbox, cfg.health = outbox, health
	background.Add(1)
	go func() {
		defer background.Done()
		outbox.run(ctx, cfg, db, destination, health)
	}()

	trackTrips := commands || cfg.eventEnabled(driveStart) || cfg.eventEnabled(driveEnd)
	trackCharges := cfg.eventEnabled(chargeEnd) || cfg.eventEnabled(chargeInterrupted) || cfg.unplugDelay > 0 || len(cfg.chargeLevels) > 0
	trackPowerDrop := cfg.eventEnabled(chargePowerDrop)
	arrivalThreshold := 0
	if cfg.eventEnabled(navigationLowBattery) {
		arrivalThreshold = cfg.arrivalBatteryPct
	}
	trackParking := cfg.eventEnabled(parkingSafety)
	trackTires := cfg.eventEnabled(tirePressure)
	fields := append([]string(nil), vehicleTopics...)
	tracker := tracker{cars: make(map[int]*vehicle), mapPages: cfg.mapStyle.pages, threshold: cfg.lowBatteryPct, trackTrips: trackTrips,
		powerScale: cfg.powerScale, trackCharges: trackCharges, trackLive: cfg.mapStyle.pages != nil && (commands || cfg.eventEnabled(driveStart)),
		arrivalThreshold: arrivalThreshold, trackPowerDrop: trackPowerDrop}
	if tracker.trackLive {
		defer func() {
			trackerMu.Lock()
			defer trackerMu.Unlock()
			for _, car := range tracker.cars {
				for _, trip := range []*trip{car.active, car.finishing} {
					if trip != nil && trip.live != nil {
						trip.live.close(trip.mapSnapshot())
					}
				}
			}
		}()
	}
	if cfg.eventEnabled(chargeStart) || commands {
		fields = append(fields, "time_to_full_charge", "charger_voltage", "charger_actual_current", "charger_power")
	}
	if cfg.eventEnabled(chargeStart) || trackCharges || trackPowerDrop || commands {
		fields = append(fields, chargeTopics...)
	}
	if trackPowerDrop {
		fields = append(fields, "charger_power")
	}

	if commands || cfg.eventEnabled(loggerHealth) {
		fields = append(fields, "healthy")
	}
	if commands || cfg.eventEnabled(updateAvailable) {
		fields = append(fields, "version", "update_version", "download_perc", "install_perc")
	}
	if commands {
		fields = append(fields, "inside_temp", "outside_temp", "odometer", "speed", "geofence", activeRouteTopic)
	}
	if trackParking || commands {
		if trackParking {
			tracker.parkingDelay = cfg.parkingDelay
		}
		fields = append(fields, "is_user_present")
		for _, sensor := range parkingSensors {
			fields = append(fields, sensor.topic)
		}
	}
	if trackTires || commands {
		for _, wheel := range tireWheels {
			fields = append(fields, "tpms_pressure_"+wheel.key, "tpms_soft_warning_"+wheel.key)
		}
	}
	if len(cfg.geofences) > 0 && cfg.eventEnabled(geofenceChange) {
		tracker.geofences = cfg.geofences
		fields = append(fields, "geofence")
	}
	if parkingReports {
		fields = append(fields, "geofence")
	}
	if trackSentry || trackStandby {
		fields = append(fields, "sentry_mode")
	}
	if trackTrips {
		fields = append(fields, tripTopics...)
		fields = append(fields, "heading", "elevation")
		if destination.images == nil && (cfg.eventEnabled(driveStart) || cfg.eventEnabled(driveEnd)) {
			log.Print("trip-map uploads require FEISHU_APP_ID and FEISHU_APP_SECRET")
		}
	}
	if cfg.eventEnabled(driveEnd) {
		fields = append(fields, "odometer")
	}
	if cfg.eventEnabled(driveEnd) || tracker.trackLive {
		fields = append(fields, "speed")
	}
	if cfg.eventEnabled(driveStart) || tracker.trackLive || arrivalThreshold > 0 {
		fields = append(fields, activeRouteTopic)
	}
	parkingWatches := make(map[int]*drainWatches)
	snapshots := func() ([]vehicleSnapshot, bool) {
		trackerMu.Lock()
		defer trackerMu.Unlock()
		vehicles := make([]vehicleSnapshot, 0, len(tracker.cars))
		for _, car := range tracker.cars {
			vehicles = append(vehicles, car.snapshot(parkingWatches[car.id]))
		}
		return vehicles, health.healthy(healthMQTT)
	}
	if cfg.healthListen != "" {
		server, err := startHealthServer(cfg.healthListen, health, cfg.mapStyle.pages, &adminServer{cfg: cfg, db: db, snapshots: snapshots})
		if err != nil {
			return err
		}
		defer server.Close()
	}
	if len(cfg.commandChats) > 0 {
		background.Add(1)
		go func() {
			defer background.Done()
			serveBotCommands(ctx, cfg, destination.images, db, snapshots)
		}()
	}
	subscriptions := make(map[string]byte)
	for _, field := range fields {
		if len(cfg.carIDs) == 0 {
			subscriptions[cfg.carTopic+"+/"+field] = 1
		}
		for carID := range cfg.carIDs {
			subscriptions[cfg.carTopic+strconv.Itoa(carID)+"/"+field] = 1
		}
	}
	clientID := cfg.clientID
	if clientID == "" {
		clientID = "tm-push-" + rand.Text()[:12]
	}

	dispatch := func(items []event) {
		for _, item := range items {
			if !cfg.eventEnabled(item.kind) && !(item.charge != nil && cfg.eventEnabled(chargeInterrupted)) {
				continue
			}
			item.observedAt = time.Now()
			item.zone = cfg.reportZone
			err := outbox.enqueue(item)
			health.observe("消息队列写入", err == nil, time.Now())
			if err != nil {
				log.Printf("cannot persist event for car %d (%s): %v", item.carID, item.kind, err)
			}
		}
	}
	if cfg.eventEnabled(chargeStart) || trackTrips || trackSentry || trackStandby || trackCharges || trackParking || trackTires {
		background.Add(1)
		go func() {
			defer background.Done()
			timer := time.NewTicker(250 * time.Millisecond)
			defer timer.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
					trackerMu.Lock()
					now := time.Now()
					for _, car := range tracker.cars {
						if e := car.readyChargeStart(now); e != nil {
							dispatch([]event{*e})
						}
						dispatch(car.notices(now))
						if e := car.unplugNotice(cfg, now); e != nil {
							dispatch([]event{*e})
						}
					}
					for carID, watch := range parkingWatches {
						watch.resume(store, tracker.cars[carID], now)
						changed := false
						for _, check := range []struct {
							watch     *sentryWatch
							kind      string
							threshold int
							enabled   bool
						}{
							{&watch.sentry, sentryEnergy, cfg.sentryThreshold, sentryEnabled},
							{&watch.standby, standbyDrain, cfg.standbyThreshold, standbyEnabled},
						} {
							before := check.watch.floor
							alert, err := check.watch.commit(now, store, carID, check.threshold)
							if err != nil {
								log.Printf("save parking drain for car %d (%s): %v", carID, check.kind, err)
							}
							if before != check.watch.floor || alert != nil {
								changed = true
							}
							if alert != nil && check.enabled {
								alert.capacity = cfg.sentryCapacity[carID]
								car := tracker.cars[carID]
								dispatch([]event{{kind: check.kind, carID: carID, carName: car.name, sentry: alert}})
							}
						}
						watch.checkpoint(store, carID, now, changed)
					}
					trackerMu.Unlock()
				}
			}
		}()
	}
	subscriptionError := make(chan error, 1)
	opts := mqtt.NewClientOptions().AddBroker(cfg.broker).
		SetClientID(clientID).SetUsername(cfg.username).SetPassword(cfg.password).
		SetCleanSession(true).SetOrderMatters(true).SetAutoReconnect(true).
		SetConnectRetry(true).SetConnectRetryInterval(5 * time.Second).SetConnectTimeout(5 * time.Second)
	opts.SetConnectionNotificationHandler(func(_ mqtt.Client, notification mqtt.ConnectionNotification) {
		switch detail := notification.(type) {
		case mqtt.ConnectionNotificationFailed:
			log.Printf("MQTT connection failed: %v", detail.Reason)
		case mqtt.ConnectionNotificationLost:
			health.observe(healthMQTT, false, time.Now())
			trackerMu.Lock()
			for id, w := range parkingWatches {
				w.checkpoint(store, id, time.Now(), true)
			}
			clear(parkingWatches)
			for _, car := range tracker.cars {
				car.ratedRangeKM, car.odometerKM = nil, nil
				car.lastFix = nil
				car.telemetry = vehicleTelemetry{healthAlerted: car.telemetry.healthAlerted}
				car.lastSpeed, car.lastSpeedAt = nil, time.Time{}
				car.navigation = nil
				car.navigationAt = time.Time{}
				car.parking = parkingWatch{notified: car.parking.notified}
				car.charge = chargeWatch{}
				car.chargingAlerts = chargingAlerts{}
				car.powerWatch = chargingPowerWatch{notified: car.powerWatch.notified}
				car.tires = tireWatch{}
				car.geofence = nil
				if car.active != nil {
					car.active.breakTrace()
					if car.active.live != nil {
						car.active.live.setSpeed(nil)
						car.active.live.setNavigation(nil)
					}
				}
			}
			trackerMu.Unlock()
			log.Print("MQTT connection lost, reconnecting")
		}
	})
	opts.SetOnConnectHandler(func(client mqtt.Client) {
		if err := subscribe(client, subscriptions); err != nil {
			select {
			case subscriptionError <- err:
			default:
			}
			return
		}
		if client.IsConnectionOpen() {
			health.observe(healthMQTT, true, time.Now())
		}
		log.Printf("subscribed to %d TeslaMate MQTT filters", len(subscriptions))
	})
	opts.SetDefaultPublishHandler(func(_ mqtt.Client, msg mqtt.Message) {
		relative, ok := strings.CutPrefix(msg.Topic(), cfg.carTopic)
		if !ok || ctx.Err() != nil {
			return
		}
		id, field, _ := strings.Cut(relative, "/")
		carID, err := strconv.Atoi(id)
		if err != nil || carID <= 0 || (len(cfg.carIDs) != 0 && !cfg.carIDs[carID]) {
			return
		}
		trackerMu.Lock()
		defer trackerMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		now, value, retained := time.Now(), string(msg.Payload()), msg.Retained()
		items := tracker.apply(carID, field, value, retained, now)
		items = append(items, tracker.cars[carID].observeCharge(field, retained, cfg, now)...)
		car := tracker.cars[carID]
		if e := car.readyChargeStart(now); e != nil {
			dispatch([]event{*e})
		}
		for _, e := range items {
			if e.kind == chargeStart && cfg.eventEnabled(chargeStart) {
				car.startingCharge = &e
			} else {
				dispatch([]event{e})
			}
		}
		if (trackSentry || trackStandby) && (field == "state" || field == "sentry_mode" || field == "geofence" || field == "battery_level" || field == ratedRangeTopic) {
			watch := parkingWatches[carID]
			if watch == nil {
				watch = &drainWatches{standby: sentryWatch{standby: true, minAge: cfg.standbyMinAge}}
				parkingWatches[carID] = watch
			}
			if trackSentry {
				watch.sentry.apply(field, strings.TrimSpace(value), retained, now)
			}
			if trackStandby {
				watch.standby.apply(field, strings.TrimSpace(value), retained, now)
			}
			if e := watch.observeParking(car, field, retained, cfg, now); e != nil {
				dispatch([]event{*e})
			}
			if field == "state" || field == "sentry_mode" {
				watch.resume(store, car, now)
				watch.checkpoint(store, carID, now, true)
			}
		}
	})

	client := mqtt.NewClient(opts)
	defer client.Disconnect(250)
	log.Printf("connecting to MQTT broker %s", cfg.broker)
	connection := client.Connect()
	select {
	case <-connection.Done():
		if err := connection.Error(); err != nil {
			return fmt.Errorf("connect to MQTT: %w", err)
		}
	case <-ctx.Done():
		return nil
	}
	select {
	case err := <-subscriptionError:
		return err
	case <-ctx.Done():
		return nil
	}
}

func subscribe(client mqtt.Client, filters map[string]byte) error {
	token := client.SubscribeMultiple(filters, nil).(*mqtt.SubscribeToken)
	if !token.WaitTimeout(10 * time.Second) {
		return fmt.Errorf("MQTT subscription timed out")
	}
	if err := token.Error(); err != nil {
		return fmt.Errorf("MQTT subscription failed: %w", err)
	}
	granted := token.Result()
	for filter := range filters {
		if qos, ok := granted[filter]; !ok || qos == 0x80 {
			return fmt.Errorf("MQTT broker rejected the subscription to %s", filter)
		}
	}
	return nil
}
