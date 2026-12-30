package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"
)

func (a *App) startMaintenanceLoop(ctx context.Context) {
	mc := a.cfg.Maintenance
	if !mc.Enabled {
		log.Printf("обслуживание БД отключено (maintenance.enabled=false)")
		return
	}
	interval := time.Duration(mc.IntervalMinutes) * time.Minute
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	vacuumEvery := time.Duration(mc.VacuumHours) * time.Hour
	if vacuumEvery <= 0 {
		vacuumEvery = 7 * 24 * time.Hour
	}
	log.Printf("обслуживание БД включено: optimize каждые %s, vacuum каждые %s (enabled=%v)",
		interval, vacuumEvery, mc.VacuumEnabled)
	go func() {
		lastVacuum := time.Now()
		if err := a.runOptimize(); err != nil {
			log.Printf("обслуживание БД (optimize, стартовое): %v", err)
		}
		if mc.VacuumEnabled {
			if err := a.runVacuum(); err != nil {
				log.Printf("обслуживание БД (vacuum, стартовое): %v", err)
			} else {
				lastVacuum = time.Now()
			}
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				log.Printf("обслуживание БД: остановка")
				return
			case <-t.C:
				if err := a.runOptimize(); err != nil {
					log.Printf("обслуживание БД (optimize): %v", err)
				}
				if mc.VacuumEnabled && time.Since(lastVacuum) >= vacuumEvery {
					if err := a.runVacuum(); err != nil {
						log.Printf("обслуживание БД (vacuum): %v", err)
					} else {
						lastVacuum = time.Now()
					}
				}
			}
		}
	}()
}

func (a *App) runOptimize() error {
	start := time.Now()
	if _, err := a.db.Exec(`PRAGMA optimize`); err != nil {
		return fmt.Errorf("PRAGMA optimize: %w", err)
	}
	log.Printf("PRAGMA optimize выполнен за %s", time.Since(start).Round(time.Millisecond))
	return nil
}

func (a *App) runVacuum() error {
	before, _ := dbFileSize(a.cfg.DBPath)
	start := time.Now()
	if _, err := a.db.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("VACUUM: %w", err)
	}
	after, _ := dbFileSize(a.cfg.DBPath)
	log.Printf("VACUUM завершён за %s: %d → %d байт (освобождено %d)",
		time.Since(start).Round(time.Millisecond), before, after, before-after)
	if _, err := a.db.Exec(`PRAGMA optimize`); err != nil {
		log.Printf("обслуживание БД: PRAGMA optimize после VACUUM: %v", err)
	}
	return nil
}

func dbFileSize(path string) (int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}
