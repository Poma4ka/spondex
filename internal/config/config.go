package config

import (
	"os"

	"spondex/pkg/env"
)

type Config struct {
	YandexToken  string `env:"YANDEX_TOKEN" validate:"required"`
	SpotifyToken string `env:"SPOTIFY_TOKEN" validate:"required"`
	DBPath       string `env:"DB_PATH" envDefault:"data/"`
	SyncInterval string `env:"SYNC_INTERVAL" envDefault:"1h"`
}

func LoadConfig() (*Config, error) {
	envFile := os.Getenv("ENV_FILE")
	if envFile == "" {
		envFile = ".env"
	}
	return env.ReadAs[Config](envFile)
}
