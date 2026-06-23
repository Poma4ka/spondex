package main

import (
	"log"

	"spondex/internal/app"
	"spondex/internal/config"
	"spondex/internal/infrastructure/spotify"
	"spondex/internal/infrastructure/yandex"
	"spondex/internal/repository/json"
	"spondex/internal/usecase/sync"
)

func main() {
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	repo := repository.NewJSONRepository(cfg.DBPath)
	yandex := yandex.NewClient(cfg.YandexToken, cfg.YandexUserID)
	spotify := spotify.NewClient(cfg.SpotifyToken)

	syncCase := sync.NewSyncUseCase(repo, yandex, spotify)
	
	application := app.NewApp(cfg, syncCase)
	
	application.Run()
}
