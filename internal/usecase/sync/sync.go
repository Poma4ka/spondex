package sync

import (
	"github.com/rs/zerolog/log"
	"spondex/internal/domain"
	"spondex/internal/repository"
	"spondex/internal/usecase"
)

type syncUseCase struct {
	repo          repository.SyncRepository
	yandexMusic   domain.Provider
	spotifyClient domain.Provider
}

var _ usecase.SyncUseCase = (*syncUseCase)(nil)

func NewSyncUseCase(repo repository.SyncRepository, yandex, spotify domain.Provider) usecase.SyncUseCase {
	return &syncUseCase{
		repo:          repo,
		yandexMusic:   yandex,
		spotifyClient: spotify,
	}
}

func (u *syncUseCase) Run() error {
	log.Info().Msg("Starting synchronization process")

	yandexTracks, err := u.yandexMusic.GetLikedTracks()
	if err != nil {
		return err
	}

	spotifyTracks, err := u.spotifyClient.GetLikedTracks()
	if err != nil {
		return err
	}

	// Simple synchronization logic:
	// 1. Load previous state
	// 2. Identify new/deleted tracks
	// 3. Apply changes to providers
	// 4. Update state

	// For MVP, just unify and save
	allTracks := append(yandexTracks, spotifyTracks...)
	
	// Deduplication (simple approach)
	uniqueTracks := make(map[string]domain.Track)
	for _, t := range allTracks {
		uniqueTracks[t.ID] = t
	}

	var tracksToSave []domain.Track
	for _, t := range uniqueTracks {
		tracksToSave = append(tracksToSave, t)
	}

	err = u.repo.Save(tracksToSave)
	if err != nil {
		return err
	}

	log.Info().Msg("Synchronization complete")
	return nil
}
