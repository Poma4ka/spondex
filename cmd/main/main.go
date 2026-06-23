package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"spondex/internal/app"
	"spondex/internal/config"
)

func main() {
	cfg, err := config.LoadConfig()
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	application := app.New(cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application.Run(ctx)
}
