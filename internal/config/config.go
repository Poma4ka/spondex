package config

import (
	"os"
	"time"

	"spondex/pkg/env"
)

type Config struct {
	HTTPAddr string `env:"HTTP_ADDR" envDefault:":8080"`
	// BaseURL is the public URL of the app, used to build the Spotify OAuth redirect URI.
	BaseURL string `env:"BASE_URL" envDefault:"http://127.0.0.1:8080"`

	// Optional HTTP basic auth for the UI; disabled when user is empty.
	BasicAuthUser     string `env:"BASIC_AUTH_USER"`
	BasicAuthPassword string `env:"BASIC_AUTH_PASSWORD" validate:"required_with=BasicAuthUser"`

	DBPath       string        `env:"DB_PATH" envDefault:"data"`
	SyncInterval time.Duration `env:"SYNC_INTERVAL" envDefault:"5m" validate:"gt=0"`
}

func LoadConfig() (*Config, error) {
	envFile := os.Getenv("ENV_FILE")
	if envFile == "" {
		envFile = ".env"
	}
	return env.ReadAs[Config](envFile)
}
