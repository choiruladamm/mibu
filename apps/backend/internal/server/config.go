// Package server provides HTTP server configuration, middleware, and route wiring.
package server

import (
	"errors"
	"os"
	"strings"
)

const (
	defaultPort = "8080"
	defaultEnv  = "development"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	DatabaseURL string
	Port        string
	Env         string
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

	return Config{
		DatabaseURL: databaseURL,
		Port:        port,
		Env:         env,
	}, nil
}
