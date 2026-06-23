package sync

import (
	"github.com/rs/zerolog/log"
	"spondex/internal/domain"
	"spondex/internal/repository/json"
)

type SyncUseCase struct {
	repo          repository.SyncRepository
	yandexMusic   domain.Provider
	spotifyClient domain.Provider
}

func NewSyncUseCase(repo repository.SyncRepository, yandex, spotify domain.Provider) *SyncUseCase {
	return &SyncUseCase{
		repo:          repo,
		yandexMusic:   yandex,
		spotifyClient: spotify,
	}
}

func (u *SyncUseCase) Run() error {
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
