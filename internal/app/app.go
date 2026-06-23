package app

import (
	"context"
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
	repo := tracks.NewJSONRepository(cfg.DBPath)
	yandexClient := yandex.NewClient(cfg.YandexToken, cfg.YandexUserID)
	spotifyClient := spotify.NewClient(cfg.SpotifyToken)

	syncCase := sync.NewSyncUseCase(repo, yandexClient, spotifyClient)
	
	return &app{
		cfg:      cfg,
		syncCase: syncCase,
	}
}

func (a *app) Run(ctx context.Context) {
	// ... rest of the code is unchanged ...

	ticker := time.NewTicker(time.Hour) // Simplified, use interval from config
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
