package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime configuration for the sms-hub server.
type Config struct {
	Port          string
	DataDir       string
	DBPath        string
	AdminUser     string
	AdminPassword string
	CookieSecure  string // "auto", "true", "false"
	SendTimeoutS  int
}

// Load reads server configuration from environment variables with sensible defaults.
func Load() Config {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8787"
	}

	dataDir := strings.TrimSpace(os.Getenv("DATA_DIR"))
	if dataDir == "" {
		dataDir = "./data"
	}

	adminUser := strings.TrimSpace(os.Getenv("ADMIN_USER"))
	if adminUser == "" {
		adminUser = "admin"
	}

	adminPassword := os.Getenv("ADMIN_PASSWORD")

	cookieSecure := strings.ToLower(strings.TrimSpace(os.Getenv("COOKIE_SECURE")))
	if cookieSecure == "" {
		cookieSecure = "auto"
	}

	sendTimeoutS := 15
	if raw := strings.TrimSpace(os.Getenv("SEND_TIMEOUT_SECONDS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			sendTimeoutS = n
		}
	}

	return Config{
		Port:          port,
		DataDir:       dataDir,
		DBPath:        filepath.Join(dataDir, "sms-hub.db"),
		AdminUser:     adminUser,
		AdminPassword: adminPassword,
		CookieSecure:  cookieSecure,
		SendTimeoutS:  sendTimeoutS,
	}
}
