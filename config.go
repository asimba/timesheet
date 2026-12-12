package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

type AdminAccount struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

type MaintenanceConfig struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"interval_minutes"`
	VacuumEnabled   bool `json:"vacuum_enabled"`
	VacuumHours     int  `json:"vacuum_hours"`
}

type Config struct {
	ListenAddr string `json:"listen_addr"`
	ListenPort int    `json:"listen_port"`
	DBPath     string `json:"db_path"`
	LogFile    string `json:"log_file,omitempty"`

	Admins []AdminAccount `json:"admins"`

	AdminUser     string `json:"admin_user,omitempty"`
	AdminPassword string `json:"admin_password,omitempty"`

	WorkEntriesEditDays int  `json:"work_entries_edit_days"`
	SessionTTLMinutes   int  `json:"session_ttl_minutes,omitempty"`
	SessionBindIP       bool `json:"session_bind_ip,omitempty"`

	TrustedProxies []string     `json:"trusted_proxies,omitempty"`
	TrustedNets    []*net.IPNet `json:"-"`

	BackupDir             string `json:"backup_dir,omitempty"`
	BackupIntervalMinutes int    `json:"backup_interval_minutes,omitempty"`
	BackupKeep            int    `json:"backup_keep,omitempty"`

	Maintenance MaintenanceConfig `json:"maintenance"`

	LockFile string `json:"lock_file,omitempty"`
}

func parseTrustedProxies(items []string) ([]*net.IPNet, error) {
	var nets []*net.IPNet
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			_, n, err := net.ParseCIDR(s)
			if err != nil {
				return nil, fmt.Errorf("некорректный CIDR в trusted_proxies: %q: %w", s, err)
			}
			nets = append(nets, n)
			continue
		}
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("некорректный IP в trusted_proxies: %q", s)
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		}
		nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return nets, nil
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1"
	}
	if cfg.ListenPort == 0 {
		cfg.ListenPort = 8080
	}
	if cfg.DBPath == "" {
		cfg.DBPath = "base.db"
	}
	if cfg.AdminUser != "" && cfg.AdminPassword != "" {
		cfg.Admins = append(cfg.Admins, AdminAccount{
			User:     cfg.AdminUser,
			Password: cfg.AdminPassword,
		})
	}
	if len(cfg.Admins) == 0 {
		return nil, errors.New("в конфигурации должен быть задан хотя бы один администратор (admins или admin_user/admin_password)")
	}
	for _, a := range cfg.Admins {
		if a.User == "" || a.Password == "" {
			return nil, errors.New("у администратора в списке admins должны быть заданы user и password")
		}
	}
	if cfg.WorkEntriesEditDays < 0 {
		cfg.WorkEntriesEditDays = 5
	}
	if cfg.SessionTTLMinutes <= 0 {
		cfg.SessionTTLMinutes = 3 * 24 * 60
	}
	if cfg.BackupIntervalMinutes <= 0 {
		cfg.BackupIntervalMinutes = 60
	}
	if cfg.BackupKeep <= 0 {
		cfg.BackupKeep = 7
	}
	if cfg.Maintenance.IntervalMinutes <= 0 {
		cfg.Maintenance.IntervalMinutes = 360
	}
	if cfg.Maintenance.VacuumHours <= 0 {
		cfg.Maintenance.VacuumHours = 168
	}
	if cfg.LockFile == "" {
		cfg.LockFile = cfg.DBPath + ".lock"
	}
	nets, err := parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	cfg.TrustedNets = nets
	return &cfg, nil
}