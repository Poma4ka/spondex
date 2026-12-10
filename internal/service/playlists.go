package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"

	"spondex/internal/domain"
)

type PlaylistSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SpotifyID  string `json:"spotifyId,omitempty"`
	YandexID   string `json:"yandexId,omitempty"`
	TrackCount int    `json:"trackCount"`
}

func (s *Service) Playlists() []PlaylistSummary {
	st := s.store.View()
	out := make([]PlaylistSummary, 0, len(st.Playlists))
	for _, pl := range st.Playlists {
		out = append(out, PlaylistSummary{
			ID: pl.ID, Name: pl.Name, SpotifyID: pl.SpotifyID, YandexID: pl.YandexID, TrackCount: len(pl.Tracks),
		})
	}
	// Liked tracks go first, as on both platforms.
	slices.SortStableFunc(out, func(a, b PlaylistSummary) int {
		return boolRank(isLiked(b)) - boolRank(isLiked(a))
	})
	return out
}

func (s *Service) Playlist(id string) (domain.Playlist, error) {
	for _, pl := range s.store.View().Playlists {
		if pl.ID == id {
			return pl, nil
		}
	}
	return domain.Playlist{}, ErrNotFound
}

// lock acquires the mutation lock without waiting for a running sync.
func (s *Service) lock() error {
	if !s.mu.TryLock() {
		return ErrBusy
	}
	return nil
}

// CreatePlaylist creates the playlist on both platforms. A one-sided playlist would be treated
// by sync as deleted on the other side, so a partial creation is rolled back.
func (s *Service) CreatePlaylist(ctx context.Context, name string) (domain.Playlist, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Playlist{}, fmt.Errorf("%w: playlist name is required", ErrInvalid)
	}
	if !s.ready() {
		return domain.Playlist{}, ErrNotReady
	}
	if err := s.lock(); err != nil {
		return domain.Playlist{}, err
	}
	defer s.mu.Unlock()

	pl := domain.Playlist{ID: newID(), Name: name, Tracks: []domain.Track{}}
	for _, p := range platforms {
		created, err := s.providers[p].CreatePlaylist(ctx, name)
		if err != nil {
			s.rollbackPlaylist(ctx, pl)
			return domain.Playlist{}, fmt.Errorf("create on %s: %w", p, err)
		}
		pl.SetPlatformID(p, created.ID)
	}

	err := s.store.Update(func(st *domain.State) error {
		st.Playlists = append(st.Playlists, pl)
		return nil
	})
	return pl, err
}

func (s *Service) rollbackPlaylist(ctx context.Context, pl domain.Playlist) {
	for _, p := range platforms {
		if id := pl.PlatformID(p); id != "" {
			if err := s.providers[p].DeletePlaylist(ctx, id); err != nil {
				log.Error().Err(err).Str("playlist", pl.Name).Str("platform", string(p)).Msg("rollback created playlist")
			}
		}
	}
}

// AddTrack adds a track (usually a search result) to the playlist on both platforms,
// looking up the counterpart on platforms where its id is unknown.
func (s *Service) AddTrack(ctx context.Context, playlistID string, t domain.Track) (domain.Track, error) {
	if err := s.lock(); err != nil {
		return domain.Track{}, err
	}
	defer s.mu.Unlock()

	pl, err := s.Playlist(playlistID)
	if err != nil {
		return domain.Track{}, err
	}

	t.ID = newID()
	t.NotFound = nil
	for _, p := range platforms {
		if t.PlatformID(p) != "" || pl.PlatformID(p) == "" {
			continue
		}
		// No exclusion here: a song already in the playlist must be reported as a duplicate.
		match, err := domain.FindMatch(ctx, s.providers[p], t.Remote(domain.Other(p)), nil)
		if err != nil {
			return domain.Track{}, fmt.Errorf("search on %s: %w", p, err)
		}
		if match == nil {
			t.MarkNotFound(p)
			continue
		}
		t.SetPlatformID(p, match.ID)
	}

	for _, existing := range pl.Tracks {
		for _, p := range platforms {
			if id := t.PlatformID(p); id != "" && domain.IDKey(p, id) == domain.IDKey(p, existing.PlatformID(p)) {
				return domain.Track{}, fmt.Errorf("%w: track is already in the playlist", ErrInvalid)
			}
		}
	}

	for _, p := range platforms {
		if id := t.PlatformID(p); id != "" && pl.PlatformID(p) != "" {
			if err := s.providers[p].AddTracks(ctx, pl.PlatformID(p), []string{id}); err != nil {
				return domain.Track{}, fmt.Errorf("add on %s: %w", p, err)
			}
		}
	}

	err = s.updatePlaylist(playlistID, func(pl *domain.Playlist) {
		pl.Tracks = append(pl.Tracks, t)
	})
	return t, err
}

// RemoveTrack removes the track from the playlist on both platforms.
func (s *Service) RemoveTrack(ctx context.Context, playlistID, trackID string) error {
	if err := s.lock(); err != nil {
		return err
	}
	defer s.mu.Unlock()

	pl, err := s.Playlist(playlistID)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(pl.Tracks, func(t domain.Track) bool { return t.ID == trackID })
	if idx < 0 {
		return ErrNotFound
	}
	t := pl.Tracks[idx]

	for _, p := range platforms {
		if id := t.PlatformID(p); id != "" && pl.PlatformID(p) != "" {
			if err := s.providers[p].RemoveTracks(ctx, pl.PlatformID(p), []string{id}); err != nil {
				return fmt.Errorf("remove on %s: %w", p, err)
			}
		}
	}

	return s.updatePlaylist(playlistID, func(pl *domain.Playlist) {
		pl.Tracks = slices.DeleteFunc(pl.Tracks, func(x domain.Track) bool { return x.ID == trackID })
	})
}

func (s *Service) updatePlaylist(id string, fn func(*domain.Playlist)) error {
	return s.store.Update(func(st *domain.State) error {
		for i := range st.Playlists {
			if st.Playlists[i].ID == id {
				fn(&st.Playlists[i])
				return nil
			}
		}
		return ErrNotFound
	})
}

// Search queries all authorized platforms and merges results that are the same song.
func (s *Service) Search(ctx context.Context, query string) ([]domain.Track, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []domain.Track{}, nil
	}

	results := make(map[domain.Platform][]domain.RemoteTrack, len(platforms))
	errs := make(map[domain.Platform]error, len(platforms))
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for _, p := range platforms {
		if !s.providers[p].Authorized() {
			continue
		}
		wg.Go(func() {
			r, err := s.providers[p].Search(ctx, query, 10)
			mu.Lock()
			defer mu.Unlock()
			results[p], errs[p] = r, err
		})
	}
	wg.Wait()

	// A failing platform does not hide results of the other one.
	var failed []error
	for _, p := range platforms {
		if err := errs[p]; err != nil {
			log.Warn().Err(err).Str("platform", string(p)).Msg("search failed")
			failed = append(failed, fmt.Errorf("search on %s: %w", p, err))
		}
	}
	if len(failed) > 0 && len(failed) == len(errs) {
		return nil, errors.Join(failed...)
	}

	merged := make([]domain.Track, 0)
	for _, p := range platforms {
		for _, r := range results[p] {
			idx := slices.IndexFunc(merged, func(t domain.Track) bool { return t.Remote(p).SameRecording(r) })
			if idx >= 0 {
				// Another release of an already listed recording on the same platform is a duplicate.
				if merged[idx].PlatformID(p) == "" {
					merged[idx].SetPlatformID(p, r.ID)
				}
				continue
			}
			t := domain.Track{Title: r.Title, Artists: r.Artists, DurationMs: r.DurationMs}
			t.SetPlatformID(p, r.ID)
			merged = append(merged, t)
		}
	}
	return merged, nil
}

func isLiked(p PlaylistSummary) bool {
	return p.SpotifyID == domain.LikedID || p.YandexID == domain.LikedID
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}
