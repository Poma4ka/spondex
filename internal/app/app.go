package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"spondex/internal/config"
	"spondex/internal/domain"
	"spondex/internal/infrastructure/spotify"
	"spondex/internal/infrastructure/yandex"
	"spondex/internal/service"
	"spondex/internal/storage"
	"spondex/internal/transport/httpapi"
	"spondex/web"
)

type App struct {
	cfg    *config.Config
	svc    *service.Service
	server *http.Server
}

func New(cfg *config.Config) (*App, error) {
	store, err := storage.NewStore(cfg.DBPath)
	if err != nil {
		return nil, err
	}

	redirectURI := strings.TrimRight(cfg.BaseURL, "/") + "/auth/spotify/callback"
	sp := spotify.NewClient(redirectURI, func(t *domain.OAuthToken) {
		if err := store.Update(func(st *domain.State) error {
			st.Spotify = t
			return nil
		}); err != nil {
			log.Error().Err(err).Msg("persist spotify token")
		}
	})

	ya := yandex.NewClient(func(t *domain.OAuthToken) {
		if err := store.Update(func(st *domain.State) error {
			st.Yandex = t
			return nil
		}); err != nil {
			log.Error().Err(err).Msg("persist yandex token")
		}
	})

	svc := service.New(store, sp, ya)

	static, err := fs.Sub(web.Static, "static")
	if err != nil {
		return nil, fmt.Errorf("static files: %w", err)
	}
	handler := httpapi.NewHandler(svc, static, httpapi.BasicAuth{
		User:     cfg.BasicAuthUser,
		Password: cfg.BasicAuthPassword,
	})

	return &App{
		cfg: cfg,
		svc: svc,
		server: &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}, nil
}

func (a *App) Run(ctx context.Context) error {
	go a.svc.Run(ctx, a.cfg.SyncInterval)

	errCh := make(chan error, 1)
	go func() {
		log.Info().Str("addr", a.cfg.HTTPAddr).Str("url", a.cfg.BaseURL).Msg("http server started")
		if err := a.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return a.server.Shutdown(shutdownCtx)
}
