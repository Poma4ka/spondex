package config

import (
	"os"

	"spondex/pkg/env"
)

type Config struct {
	YandexToken  string `env:"YANDEX_TOKEN,required"`
	YandexUserID string `env:"YANDEX_USER_ID,required"`
	SpotifyToken string `env:"SPOTIFY_TOKEN,required"`
	DBPath       string `env:"DB_PATH" envDefault:"data.json"`
	SyncInterval string `env:"SYNC_INTERVAL" envDefault:"1h"`
}

func LoadConfig() (*Config, error) {
	envFile := os.Getenv("ENV_FILE")
	if envFile == "" {
		envFile = ".env"
	}
	return env.ReadAs[Config](envFile)
}
