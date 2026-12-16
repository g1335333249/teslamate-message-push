package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"
)

const (
	healthMQTT = "MQTT 连接"
	healthDB   = "TeslaMate 数据库查询"
)

type healthFault struct {
	since, recovered time.Time
	notified         bool
}

type healthMonitor struct {
	hub   *settingsHub
	mu    sync.Mutex
	delay time.Duration
	items map[string]healthFault
}

func (m *healthMonitor) observe(component string, healthy bool, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fault := m.items[component]
	if !healthy {
		if fault.since.IsZero() {
			fault.since = now
		}
		fault.recovered = time.Time{}
		m.items[component] = fault
		return
	}
	if fault.since.IsZero() || !fault.recovered.IsZero() {
		return
	}
	if m.delay == 0 || (!fault.notified && now.Sub(fault.since) < m.delay) {
		delete(m.items, component)
		return
	}
	fault.recovered = now
	m.items[component] = fault
}

func (m *healthMonitor) healthy(component string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if component != "" {
		fault, found := m.items[component]
		return !found || !fault.recovered.IsZero()
	}
	for _, fault := range m.items {
		if fault.recovered.IsZero() {
			return false
		}
	}
	return true
}

func (m *healthMonitor) pending(now time.Time) (down, recovered map[string]healthFault) {
	m.mu.Lock()
	defer m.mu.Unlock()
	down, recovered = make(map[string]healthFault), make(map[string]healthFault)
	for name, fault := range m.items {
		if !fault.recovered.IsZero() {
			recovered[name] = fault
		} else if !fault.notified && now.Sub(fault.since) >= m.delay {
			down[name] = fault
		}
	}
	return down, recovered
}

func (m *healthMonitor) acknowledge(items map[string]healthFault) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, sent := range items {
		current, ok := m.items[name]
		if !ok || !current.since.Equal(sent.since) {
			continue
		}
		if sent.recovered.IsZero() {
			current.notified = true
			m.items[name] = current
		} else if current.recovered.Equal(sent.recovered) {
			delete(m.items, name)
		}
	}
}

func runHealthMonitor(ctx context.Context, m *healthMonitor, db *sql.DB, destination feishu, zone *time.Location) {
	const interval = 30 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if db != nil {
			checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err := db.ExecContext(checkCtx, `
SELECT (SELECT id FROM cars LIMIT 1), (SELECT preferred_range FROM settings LIMIT 1),
       (SELECT id FROM drives LIMIT 1), (SELECT id FROM positions LIMIT 1),
       (SELECT cost FROM charging_processes LIMIT 1), (SELECT fast_charger_type FROM charges LIMIT 1)`)
			cancel()
			m.observe(healthDB, err == nil, time.Now())
			if err != nil && ctx.Err() == nil {
				log.Printf("TeslaMate database health query failed: %v", err)
			}
		}
		m.mu.Lock()
		if m.hub != nil {
			m.delay = m.hub.latest.Load().healthDelay
		}
		delay := m.delay
		m.mu.Unlock()
		if delay > 0 {
			now := time.Now()
			down, recovered := m.pending(now)
			for _, batch := range []map[string]healthFault{down, recovered} {
				if len(batch) == 0 {
					continue
				}
				sendCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
				err := destination.sendCard(sendCtx, healthCard(batch, now.In(zone)))
				cancel()
				if err == nil {
					m.acknowledge(batch)
				} else if ctx.Err() == nil {
					log.Printf("health notification delivery failed: %v", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func healthCard(items map[string]healthFault, now time.Time) feishuCard {
	names := make([]string, 0, len(items))
	for name := range items {
		names = append(names, name)
	}
	sort.Strings(names)
	title, palette := "推送服务异常", "red"
	if !items[names[0]].recovered.IsZero() {
		title, palette = "推送服务已恢复", "green"
	}
	card := newTeslaMateCard(title, palette)
	for _, name := range names {
		fault := items[name]
		end := now
		if !fault.recovered.IsZero() {
			end = fault.recovered
		}
		text := fmt.Sprintf("%s · %s 起 · %s", name, fault.since.In(now.Location()).Format("01-02 15:04"), formatDurationMinutes(int(end.Sub(fault.since)/time.Minute)))
		card.Elements = append(card.Elements, cardElement{Tag: "div", Text: plain(text)})
	}
	return card
}

func startHealthServer(address string, monitor *healthMonitor, maps *tripMapPages, admin *adminServer) (*http.Server, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("listen for health checks: %w", err)
	}
	mux := http.NewServeMux()
	if admin != nil && admin.cfg.adminPassword != "" {
		mux.Handle("/admin/", admin)
	}
	if maps != nil {
		maps.register(mux)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !monitor.healthy("") {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 15 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("health server failed: %v", err)
		}
	}()
	return server, nil
}

func checkHealth(ctx context.Context, address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("HEALTH_LISTEN must define the health server address")
	}
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	if host == "::" {
		host = "::1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/healthz", nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned HTTP %d", resp.StatusCode)
	}
	return nil
}
