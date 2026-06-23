package app

import (
	"time"

	"github.com/rs/zerolog/log"
	"spondex/internal/config"
	"spondex/internal/usecase/sync"
)

type App struct {
	cfg      *config.Config
	syncCase *sync.SyncUseCase
}

func NewApp(cfg *config.Config, syncCase *sync.SyncUseCase) *App {
	return &App{
		cfg:      cfg,
		syncCase: syncCase,
	}
}

func (a *App) Run() {
	ticker := time.NewTicker(time.Hour) // Simplified, use interval from config
	defer ticker.Stop()

	log.Info().Msg("Application started")
	
	for {
		err := a.syncCase.Run()
		if err != nil {
			log.Error().Err(err).Msg("Synchronization failed")
		}

		<-ticker.C
	}
}
