package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

var version = "dev"

// Only the offline updater accepts the old container's settings. Never read
// legacy variables during normal startup or serialize any credential.
func prepareUpdate(input io.Reader, out io.Writer) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	var env []string
	if err = json.NewDecoder(io.LimitReader(input, 4<<20)).Decode(&env); err != nil {
		return fmt.Errorf("无法读取旧容器配置")
	}
	cfg.store, err = openUsageStore(cfg.dataDir)
	if err != nil {
		return err
	}
	defer cfg.store.db.Close()
	hub, err := newHub(cfg)
	if err != nil {
		return err
	}
	c := hub.latest.Load()
	if c.on("backup") {
		dir := filepath.Join(cfg.dataDir, "backups")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		path := filepath.Join(dir, time.Now().UTC().Format("20060102-150405.000000000")+".db")
		if err = cfg.store.db.View(func(tx *bolt.Tx) error { return tx.CopyFile(path, 0600) }); err != nil {
			return err
		}
	}
	legacy := map[string]string{}
	imported := 0
	for _, line := range env {
		k, v, ok := strings.Cut(line, "=")
		_, setting := c.prefs.Values[k]
		if ok && (k == "EVENTS" || setting && strings.ToUpper(k) == k) {
			legacy[k] = v
		}
	}
	if len(legacy) > 0 && c.prefs.Revision == 0 {
		imported = len(legacy)
		p, e := migrateSettings(legacy)
		if e != nil {
			return e
		}
		if err = hub.save(p); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "# backup=%t rollback=%t imported=%d\n", c.on("backup"), c.on("rollback"), imported)
	if err == nil && len(legacy) > 0 {
		// Only for a rollback to the legacy image. Compose resolves values
		// locally from the existing .env, even when this script was pre-pulled.
		fmt.Fprintln(out, "services:\n  teslamate-message-push:\n    environment:")
		for k := range legacy {
			if _, err = fmt.Fprintf(out, "      %s: \"${%s:-}\"\n", k, k); err != nil {
				return err
			}
		}
	}
	return err
}
