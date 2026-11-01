// Package config reads settings from environment variables, loading a local
// .env file first when one exists (real env vars always win).
package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	SQLServer   string
	SQLDatabase string
	SQLUser     string
	SQLPassword string

	RedisAddr     string
	RedisPassword string

	APIPort     string
	StreamPort  string
	RouterPort  string
	MetricsPort string // canary engine's /metrics + /healthz

	Environment     string // default environment when a request doesn't name one
	AdminToken      string // bearer token for /api (dashboard, Postman)
	DashboardOrigin string // allowed CORS origin
	AlertWebhookURL string // optional: POSTed on every auto-rollback

	CanaryInterval time.Duration
	StaleAfterDays int
}

func Load() Config {
	loadDotEnv()
	return Config{
		SQLServer:   os.Getenv("AZURE_SQL_SERVER"),
		SQLDatabase: os.Getenv("AZURE_SQL_DATABASE"),
		SQLUser:     os.Getenv("AZURE_SQL_USER"),
		SQLPassword: os.Getenv("AZURE_SQL_PASSWORD"),

		RedisAddr:     get("REDIS_ADDR", "localhost:6379"),
		RedisPassword: os.Getenv("REDIS_PASSWORD"),

		APIPort:     get("API_PORT", "8080"),
		StreamPort:  get("STREAM_PORT", "8081"),
		RouterPort:  get("ROUTER_PORT", "8090"),
		MetricsPort: get("CANARY_METRICS_PORT", "8082"),

		Environment:     get("ENVIRONMENT", "dev"),
		AdminToken:      os.Getenv("ADMIN_TOKEN"),
		DashboardOrigin: get("DASHBOARD_ORIGIN", "http://localhost:5173"),
		AlertWebhookURL: os.Getenv("ALERT_WEBHOOK_URL"),

		CanaryInterval: getDuration("CANARY_INTERVAL", 5*time.Second),
		StaleAfterDays: getInt("STALE_AFTER_DAYS", 14),
	}
}

func get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getInt(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return def
}

func getDuration(key string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return d
	}
	return def
}

// loadDotEnv looks for .env in the current folder and up to three parents,
// so `go run ./cmd/api` works from platform/ while .env sits at the repo root.
func loadDotEnv() {
	dir, _ := os.Getwd()
	for i := 0; i < 4; i++ {
		if f, err := os.Open(filepath.Join(dir, ".env")); err == nil {
			parseDotEnv(f)
			f.Close()
			return
		}
		dir = filepath.Dir(dir)
	}
}

func parseDotEnv(f *os.File) {
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
			v = strings.ReplaceAll(v[1:len(v)-1], `\'`, `'`)
		case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			os.Setenv(k, v)
		}
	}
}
