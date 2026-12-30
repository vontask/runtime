// Package settings reads the server's configuration from environment variables.
package settings

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
)

const masterLength = 32

// Settings holds validated configuration. Never log it.
type Settings struct {
	// Database is a PostgreSQL connection URL.
	Database string

	// Listen is the TCP address to serve on.
	Listen string

	// Origin is the public URL's scheme and host. Browser requests must come from it.
	Origin *url.URL

	// Master wraps the data key of every secret version.
	Master []byte

	// Setup authorises creation of the first administrator. The server generates one when it is empty.
	Setup string

	// Dashboard is a directory of built dashboard files, or empty to serve only the API.
	Dashboard string

	Level slog.Level
}

// Load reads variables through lookup, normally os.Getenv, and reports every problem at once.
func Load(lookup func(string) string) (Settings, error) {
	settings := Settings{
		Database:  lookup("RUNTIME_DATABASE_URL"),
		Listen:    lookup("RUNTIME_LISTEN"),
		Setup:     lookup("RUNTIME_SETUP_TOKEN"),
		Dashboard: lookup("RUNTIME_DASHBOARD_DIR"),
	}

	var problems []error

	if settings.Database == "" {
		problems = append(problems, errors.New("RUNTIME_DATABASE_URL is required"))
	}

	if settings.Listen == "" {
		settings.Listen = "127.0.0.1:8080"
	}

	origin, err := locate(lookup("RUNTIME_PUBLIC_URL"))

	if err != nil {
		problems = append(problems, err)
	}

	master, err := unlock(lookup("RUNTIME_MASTER_KEY_FILE"))

	if err != nil {
		problems = append(problems, err)
	}

	if level := lookup("RUNTIME_LOG_LEVEL"); level != "" {
		if err := settings.Level.UnmarshalText([]byte(level)); err != nil {
			problems = append(problems, errors.New("RUNTIME_LOG_LEVEL must be debug, info, warn, or error"))
		}
	}

	settings.Origin = origin
	settings.Master = master

	return settings, errors.Join(problems...)
}

func locate(address string) (*url.URL, error) {
	if address == "" {
		address = "http://localhost:8080"
	}

	origin, err := url.Parse(strings.TrimSuffix(address, "/"))

	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Host == "" || origin.Path != "" {
		return nil, errors.New("RUNTIME_PUBLIC_URL must be an http or https address without a path")
	}

	return origin, nil
}

func unlock(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("RUNTIME_MASTER_KEY_FILE is required")
	}

	content, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("read RUNTIME_MASTER_KEY_FILE: %w", err)
	}

	master, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(content)))

	if err != nil || len(master) != masterLength {
		return nil, fmt.Errorf("RUNTIME_MASTER_KEY_FILE must contain %d bytes encoded as base64", masterLength)
	}

	return master, nil
}
