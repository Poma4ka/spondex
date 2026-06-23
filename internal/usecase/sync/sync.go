package sync

import (
	"github.com/rs/zerolog/log"

	"spondex/internal/domain"
	"spondex/internal/repository"
	"spondex/internal/usecase"
)

type syncUseCase struct {
	repo          repository.TracksRepository
	yandexMusic   domain.Provider
	spotifyClient domain.Provider
}

var _ usecase.SyncUseCase = (*syncUseCase)(nil)

func NewSyncUseCase(repo repository.TracksRepository, yandex, spotify domain.Provider) usecase.SyncUseCase {
	return &syncUseCase{
		repo:          repo,
		yandexMusic:   yandex,
		spotifyClient: spotify,
	}
}

func (u *syncUseCase) Run() error {
	log.Info().Msg("Starting synchronization process")

	// 1. Get current tracks from platforms
	yandexTracks, err := u.yandexMusic.GetLikedTracks()
	if err != nil {
		return err
	}
	spotifyTracks, err := u.spotifyClient.GetLikedTracks()
	if err != nil {
		return err
	}

	// 2. Load DB state
	dbTracks, err := u.repo.Load()
	if err != nil {
		return err
	}

	// 3. Diffing logic
	// Helper to make maps
	toSet := func(tracks []domain.Track) map[string]domain.Track {
		m := make(map[string]domain.Track)
		for _, t := range tracks {
			m[t.ID] = t
		}
		return m
	}

	dbMap := toSet(dbTracks)
	yandexMap := toSet(yandexTracks)
	spotifyMap := toSet(spotifyTracks)

	// Identify new tracks on platforms not in DB
	for id, track := range yandexMap {
		if _, exists := dbMap[id]; !exists {
			// Found on YM but not in DB -> must be on Spotify
			if _, exists := spotifyMap[id]; !exists {
				_ = u.spotifyClient.AddTrack(track)
			}
		}
	}
	for id, track := range spotifyMap {
		if _, exists := dbMap[id]; !exists {
			if _, exists := yandexMap[id]; !exists {
				_ = u.yandexMusic.AddTrack(track)
			}
		}
	}

	// Identify removed tracks from platforms present in DB
	for id, track := range dbMap {
		if _, exists := yandexMap[id]; !exists {
			_ = u.spotifyClient.RemoveTrack(track)
		}
		if _, exists := spotifyMap[id]; !exists {
			_ = u.yandexMusic.RemoveTrack(track)
		}
	}

	// 4. Update DB
	allUnique := make(map[string]domain.Track)
	for _, t := range yandexTracks {
		allUnique[t.ID] = t
	}
	for _, t := range spotifyTracks {
		allUnique[t.ID] = t
	}

	var tracksToSave []domain.Track
	for _, t := range allUnique {
		tracksToSave = append(tracksToSave, t)
	}

	err = u.repo.Save(tracksToSave)
	if err != nil {
		return err
	}

	log.Info().Msg("Synchronization complete")
	return nil
}
