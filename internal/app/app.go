package app

import (
	"context"
	"os"
	"time"

	"github.com/rs/zerolog/log"

	"spondex/internal/config"
	"spondex/internal/infrastructure/spotify"
	"spondex/internal/infrastructure/yandex"
	"spondex/internal/repository/tracks"
	"spondex/internal/usecase"
	"spondex/internal/usecase/sync"
)

type App interface {
	Run(ctx context.Context)
}

type app struct {
	cfg      *config.Config
	syncCase usecase.SyncUseCase
}

func New(cfg *config.Config) App {
	err := os.MkdirAll(cfg.DBPath, os.ModeDir)
	if err != nil {
		log.Fatal().Err(err).Msg("failed create db dir")
	}

	tracksRepo := tracks.NewJSONRepository(cfg.DBPath)

	yandexClient := yandex.NewClient(cfg.YandexToken, "")
	userID, err := yandexClient.GetUserID()
	if err != nil {
		log.Fatal().Err(err).Msg("failed to get yandex user id")
	}
	yandexClient = yandex.NewClient(cfg.YandexToken, userID)

	spotifyClient := spotify.NewClient(cfg.SpotifyToken)

	syncCase := sync.NewSyncUseCase(tracksRepo, yandexClient, spotifyClient)

	return &app{
		cfg:      cfg,
		syncCase: syncCase,
	}
}

func (a *app) Run(ctx context.Context) {
	interval, err := time.ParseDuration(a.cfg.SyncInterval)
	if err != nil {
		log.Warn().Err(err).Msg("failed to parse sync interval, defaulting to 1h")
		interval = time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Info().Msg("Application started")

	for {
		select {
		case <-ctx.Done():
			log.Info().Msg("Application stopping")
			return
		case <-ticker.C:
			err := a.syncCase.Run()
			if err != nil {
				log.Error().Err(err).Msg("Synchronization failed")
			}
		}
	}
}
