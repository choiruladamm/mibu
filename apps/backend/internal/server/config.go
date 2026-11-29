// Package server provides HTTP server configuration, middleware, and route wiring.
package server

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
)

const (
	defaultPort = "8080"
	defaultEnv  = "development"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	DatabaseURL     string
	Port            string
	Env             string
	GoogleClientIDs []string
	MinAppVersion   string
}

// LoadConfig reads server configuration from environment variables.
func LoadConfig() (Config, error) {
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return Config{}, errors.New("server: database url is required")
	}

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultPort
	}

	env := strings.TrimSpace(os.Getenv("APP_ENV"))
	if env == "" {
		env = defaultEnv
	}

	googleClientIDs := parseCSVEnv(os.Getenv("GOOGLE_CLIENT_IDS"))

	minAppVersion := strings.TrimSpace(os.Getenv("MIN_APP_VERSION"))
	if minAppVersion != "" {
		if _, err := auth.ParseVersion(minAppVersion); err != nil {
			return Config{}, fmt.Errorf("invalid min app version %q: %w", minAppVersion, err)
		}
	}

	return Config{
		DatabaseURL:     databaseURL,
		Port:            port,
		Env:             env,
		GoogleClientIDs: googleClientIDs,
		MinAppVersion:   minAppVersion,
	}, nil
}

func parseCSVEnv(raw string) []string {
	values := []string{}

	for item := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			values = append(values, trimmed)
		}
	}

	return values
}
