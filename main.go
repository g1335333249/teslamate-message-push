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
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
		style.tileURL = ""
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
	var background sync.WaitGroup
	var trackerMu sync.Mutex
	reportsEnabled := cfg.postgres != ""
	sentryEnabled := cfg.eventEnabled(sentryEnergy)
	trackSentry := reportsEnabled || sentryEnabled
	var store *usageStore
	if trackSentry {
		var err error
		store, err = openUsageStore(cfg.dataDir)
		if err != nil {
			return fmt.Errorf("open local usage database: %w", err)
		}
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
		activated, err := store.activateReports(cfg.reportZone.String(), midnight(time.Now().In(cfg.reportZone)))
		if err != nil {
			return fmt.Errorf("initialize usage reports: %w", err)
		}
		background.Add(1)
		go func() {
			defer background.Done()
			runUsageReports(ctx, cfg, store, db, destination, activated)
		}()
		log.Printf("usage reports scheduled at 10:00 in %s", cfg.reportZone)
	}
	pending := make(chan event, 128)
	background.Add(1)
	go func() {
		defer background.Done()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case item := <-pending:
				if item.charge != nil {
					if db != nil {
						queryCtx, cancelQuery := context.WithTimeout(ctx, 2*time.Second)
						err := addChargeDetails(queryCtx, db, item.carID, item.charge)
						cancelQuery()
						if err != nil && ctx.Err() == nil {
							log.Printf("read charging session for car %d: %v", item.carID, err)
						}
					}
					if item.charge.interrupted() && cfg.eventEnabled(chargeInterrupted) {
						item.kind = chargeInterrupted
					} else if !cfg.eventEnabled(chargeEnd) {
						continue
					}
				}
				if err := destination.sendEvent(ctx, item, cfg.mapStyle); err != nil && ctx.Err() == nil {
					log.Printf("delivery failed for car %d (%s): %v", item.carID, item.kind, err)
				}
			}
		}
	}()

	trackTrips := cfg.eventEnabled(driveStart) || cfg.eventEnabled(driveEnd)
	trackCharges := cfg.eventEnabled(chargeEnd) || cfg.eventEnabled(chargeInterrupted)
	trackParking := cfg.eventEnabled(parkingSafety)
	trackTires := cfg.eventEnabled(tirePressure)
	fields := append([]string(nil), vehicleTopics...)
	tracker := tracker{cars: make(map[int]*vehicle), threshold: cfg.lowBatteryPct, trackTrips: trackTrips,
		powerScale: cfg.powerScale, trackCharges: trackCharges}
	if trackCharges {
		fields = append(fields, "charging_state", "charge_limit_soc", "charge_energy_added", "scheduled_charging_start_time", "plugged_in")
	}
	if trackParking {
		tracker.parkingDelay = cfg.parkingDelay
		fields = append(fields, "is_user_present")
		for _, sensor := range parkingSensors {
			fields = append(fields, sensor.topic)
		}
	}
	if trackTires {
		for _, wheel := range tireWheels {
			fields = append(fields, "tpms_pressure_"+wheel.key, "tpms_soft_warning_"+wheel.key)
		}
	}
	if len(cfg.geofences) > 0 && cfg.eventEnabled(geofenceChange) {
		tracker.geofences = cfg.geofences
		fields = append(fields, "geofence")
	}
	if trackSentry {
		fields = append(fields, "sentry_mode")
	}
	if trackTrips {
		fields = append(fields, tripTopics...)
		if destination.images == nil {
			log.Print("trip-map uploads require FEISHU_APP_ID and FEISHU_APP_SECRET")
		}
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
	sentryWatches := make(map[int]*sentryWatch)
	dispatch := func(items []event) {
		for _, item := range items {
			if !cfg.eventEnabled(item.kind) && !(item.charge != nil && cfg.eventEnabled(chargeInterrupted)) {
				continue
			}
			select {
			case pending <- item:
			default:
				log.Printf("delivery queue full, dropped car %d event (%s)", item.carID, item.kind)
			}
		}
	}
	if trackTrips || trackSentry || trackCharges || trackParking || trackTires {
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
						dispatch(car.notices(now))
					}
					for carID, watch := range sentryWatches {
						alert, err := watch.commit(now, store, carID, cfg.sentryThreshold)
						if err != nil {
							log.Printf("save sentry drain for car %d: %v", carID, err)
						}
						if alert != nil && sentryEnabled {
							alert.capacity = cfg.sentryCapacity[carID]
							car := tracker.cars[carID]
							dispatch([]event{{kind: sentryEnergy, carID: carID, carName: car.name, sentry: alert}})
						}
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
			trackerMu.Lock()
			clear(sentryWatches)
			for _, car := range tracker.cars {
				car.parking = parkingWatch{notified: car.parking.notified}
				car.charge = chargeWatch{}
				car.tires = tireWatch{}
				car.geofence = nil
				if car.active != nil {
					car.active.breakTrace()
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
		dispatch(tracker.apply(carID, field, value, retained, now))
		if trackSentry && (field == "state" || field == "sentry_mode" || field == "battery_level") {
			watch := sentryWatches[carID]
			if watch == nil {
				watch = &sentryWatch{}
				sentryWatches[carID] = watch
			}
			watch.apply(field, strings.TrimSpace(value), retained, now)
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
