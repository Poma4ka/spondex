package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog/log"

	"spondex/internal/domain"
)

var platforms = []domain.Platform{domain.Spotify, domain.Yandex}

const (
	syncTimeout   = 2 * time.Minute
	lookupTimeout = 20 * time.Second
	lookupBatch   = 20
)

// Sync reconciles all playlists on both platforms.
//
// Every linked playlist keeps a snapshot of tracks from the previous sync. A track missing from
// a platform compared to the snapshot was removed there and is removed from the other platform;
// a track absent from the snapshot was added and is copied to the other platform. On the first run
// the snapshot is empty, so both platforms are merged.
func (s *Service) Sync(ctx context.Context) error {
	if !s.ready() {
		return ErrNotReady
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncing.Store(true)
	defer s.syncing.Store(false)

	started := time.Now()
	log.Info().Msg("sync started")
	pass, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	err := s.sync(pass)

	errText := ""
	if err != nil {
		errText = err.Error()
	}
	if uerr := s.store.Update(func(st *domain.State) error {
		st.LastSync = time.Now()
		st.LastError = errText
		return nil
	}); uerr != nil && err == nil {
		err = uerr
	}
	log.Info().Dur("took", time.Since(started)).AnErr("error", err).Msg("sync finished")
	return err
}

func (s *Service) sync(ctx context.Context) error {
	if err := s.resetNotFound(); err != nil {
		return err
	}
	var errs []error
	playlists, err := s.linkPlaylists(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("link playlists: %w", err))
	}

	for _, pl := range playlists {
		if ctx.Err() != nil {
			break
		}
		log.Info().Str("playlist", pl.Name).Msg("syncing playlist")
		if err := s.syncPlaylist(ctx, pl); err != nil {
			errs = append(errs, fmt.Errorf("playlist %q: %w", pl.Name, err))
		}
	}
	return errors.Join(append(errs, ctx.Err())...)
}

// linkPlaylists pairs playlists across platforms by name and creates the missing counterparts
// for playlists seen for the first time. Playlists deleted on a platform are deleted on the other one.
func (s *Service) linkPlaylists(ctx context.Context) ([]domain.Playlist, error) {
	remote := make(map[domain.Platform][]domain.RemotePlaylist, len(platforms))
	for _, p := range platforms {
		list, err := s.providers[p].Playlists(ctx)
		if err != nil {
			return nil, err
		}
		remote[p] = list
	}

	st := s.store.View()
	known := make(map[domain.Platform]map[string]bool, len(platforms))
	exists := make(map[domain.Platform]map[string]bool, len(platforms))
	for _, p := range platforms {
		known[p] = map[string]bool{}
		exists[p] = map[string]bool{}
		for _, rp := range remote[p] {
			exists[p][rp.ID] = true
		}
	}

	var (
		playlists []domain.Playlist
		ready     []domain.Playlist
		errs      []error
	)
	for _, pl := range st.Playlists {
		gone := false
		for _, p := range platforms {
			id := pl.PlatformID(p)
			if id != "" {
				known[p][id] = true
			}
			if id == "" || !exists[p][id] {
				gone = true
			}
		}
		if !gone {
			playlists = append(playlists, pl)
			if (pl.SpotifyID == domain.LikedID) != (pl.YandexID == domain.LikedID) {
				errs = append(errs, fmt.Errorf("playlist %q: liked tracks must be linked to the other platform's liked tracks", pl.Name))
				continue
			}
			ready = append(ready, pl)
			continue
		}
		if !exists[domain.Spotify][pl.SpotifyID] && !exists[domain.Yandex][pl.YandexID] {
			continue
		}
		if pl.Tracks == nil || pl.SpotifyID == "" || pl.YandexID == "" ||
			pl.SpotifyID == domain.LikedID || pl.YandexID == domain.LikedID {
			playlists = append(playlists, pl)
			errs = append(errs, fmt.Errorf("playlist %q: counterpart missing; verify the link before removing either playlist", pl.Name))
			continue
		}

		// A synced playlist deleted on one platform is deleted everywhere.
		for _, p := range platforms {
			id := pl.PlatformID(p)
			if id == "" || id == domain.LikedID || !exists[p][id] {
				continue
			}
			if err := s.providers[p].DeletePlaylist(ctx, id); err != nil {
				// Kept in state so the deletion is retried on the next sync.
				errs = append(errs, fmt.Errorf("delete %q on %s: %w", pl.Name, p, err))
				playlists = append(playlists, pl)
				break
			}
			log.Info().Str("playlist", pl.Name).Str("platform", string(p)).Msg("playlist deleted")
		}
	}

	var fresh []domain.Playlist
	for _, sp := range remote[domain.Spotify] {
		if !known[domain.Spotify][sp.ID] {
			fresh = append(fresh, domain.Playlist{ID: newID(), Name: sp.Name, SpotifyID: sp.ID})
		}
	}
	for _, yp := range remote[domain.Yandex] {
		if known[domain.Yandex][yp.ID] {
			continue
		}
		idx := slices.IndexFunc(fresh, func(pl domain.Playlist) bool {
			// Liked tracks are paired only with each other, never with a regular playlist of the same name.
			return pl.YandexID == "" &&
				(pl.SpotifyID == domain.LikedID) == (yp.ID == domain.LikedID) &&
				domain.NormalizeTitle(pl.Name) == domain.NormalizeTitle(yp.Name)
		})
		if idx >= 0 {
			fresh[idx].YandexID = yp.ID
			continue
		}
		fresh = append(fresh, domain.Playlist{ID: newID(), Name: yp.Name, YandexID: yp.ID})
	}

	for _, pl := range fresh {
		if pl.SpotifyID != "" && pl.YandexID != "" {
			playlists = append(playlists, pl)
			ready = append(ready, pl)
		}
	}
	if err := s.store.Update(func(state *domain.State) error {
		state.Playlists = playlists
		return nil
	}); err != nil {
		return nil, errors.Join(append(errs, err)...)
	}

	for _, pl := range fresh {
		if ctx.Err() != nil {
			break
		}
		if pl.SpotifyID != "" && pl.YandexID != "" {
			continue
		}
		if pl.SpotifyID == domain.LikedID || pl.YandexID == domain.LikedID {
			errs = append(errs, fmt.Errorf("playlist %q: liked tracks must be linked to the other platform's liked tracks", pl.Name))
			continue
		}
		missing := domain.Spotify
		if pl.YandexID == "" {
			missing = domain.Yandex
		}
		created, err := s.providers[missing].CreatePlaylist(ctx, pl.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("create %q on %s: %w", pl.Name, missing, err))
			continue
		}
		pl.SetPlatformID(missing, created.ID)
		if err := s.store.Update(func(state *domain.State) error {
			state.Playlists = append(state.Playlists, pl)
			return nil
		}); err != nil {
			return ready, errors.Join(append(errs, err)...)
		}
		log.Info().Str("playlist", pl.Name).Str("platform", string(missing)).Msg("playlist created")
		ready = append(ready, pl)
	}
	return ready, errors.Join(errs...)
}

func (s *Service) syncPlaylist(ctx context.Context, pl domain.Playlist) error {
	active := map[domain.Platform]bool{}
	current := map[domain.Platform][]domain.RemoteTrack{}
	present := map[domain.Platform]map[string]bool{}
	for _, p := range platforms {
		present[p] = map[string]bool{}
		id := pl.PlatformID(p)
		if id == "" {
			continue
		}
		tracks, err := s.providers[p].PlaylistTracks(ctx, id)
		if err != nil {
			return err
		}
		active[p] = true
		current[p] = tracks
		for _, t := range tracks {
			present[p][domain.IDKey(p, t.ID)] = true
		}
	}

	toAdd := map[domain.Platform][]string{}
	toRemove := map[domain.Platform][]string{}

	// Removals: a snapshot track that disappeared from any platform is removed everywhere.
	kept := make([]domain.Track, 0, len(pl.Tracks))
	var removedTracks []domain.Track
	for _, t := range pl.Tracks {
		removed := false
		for _, p := range platforms {
			id := t.PlatformID(p)
			if active[p] && id != "" && !present[p][domain.IDKey(p, id)] {
				removed = true
			}
		}
		if !removed {
			kept = append(kept, t)
			continue
		}
		removedTracks = append(removedTracks, t)
		for _, p := range platforms {
			id := t.PlatformID(p)
			if active[p] && id != "" && present[p][domain.IDKey(p, id)] {
				toRemove[p] = append(toRemove[p], id)
			}
		}
	}

	known := map[domain.Platform]map[string]bool{}
	for _, p := range platforms {
		known[p] = map[string]bool{}
		// Built from the whole snapshot: tracks being removed must not look like new additions.
		for _, t := range pl.Tracks {
			if id := t.PlatformID(p); id != "" {
				known[p][domain.IDKey(p, id)] = true
			}
		}
	}

	// Additions: tracks on a platform that are not in the snapshot.
	observedNewTracks := false
	for _, p := range platforms {
		o := domain.Other(p)
		for _, r := range current[p] {
			if known[p][domain.IDKey(p, r.ID)] {
				continue
			}
			known[p][domain.IDKey(p, r.ID)] = true
			if r.Title == "" {
				continue // presence only: details are unavailable, nothing to match
			}

			observedNewTracks = true
			// A track previously missing on p was added there by hand: just link it.
			if idx := slices.IndexFunc(kept, func(t domain.Track) bool {
				return t.PlatformID(p) == "" && t.Remote(o).Matches(r)
			}); idx >= 0 {
				kept[idx].SetPlatformID(p, r.ID)
				kept[idx].NotFound = slices.DeleteFunc(kept[idx].NotFound, func(x domain.Platform) bool { return x == p })
				continue
			}

			t := domain.Track{ID: newID(), Title: r.Title, Artists: r.Artists, DurationMs: r.DurationMs}
			t.SetPlatformID(p, r.ID)
			kept = append(kept, t)
		}
	}

	kept = mergeHalves(kept)
	if observedNewTracks {
		// Checkpoint observed IDs while keeping removals queued until their writes succeed.
		observed := slices.Concat(kept, removedTracks)
		if err := s.updatePlaylist(pl.ID, func(pl *domain.Playlist) { pl.Tracks = observed }); err != nil {
			return err
		}
	}

	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	counterpart := func(t *domain.Track, o domain.Platform, r domain.RemoteTrack) error {
		match, err := domain.FindMatch(lookupCtx, s.providers[o], r, func(id string) bool { return known[o][domain.IDKey(o, id)] })
		if err != nil {
			return fmt.Errorf("search on %s: %w", o, err)
		}
		if match == nil {
			t.MarkNotFound(o)
			return nil
		}
		t.SetPlatformID(o, match.ID)
		known[o][domain.IDKey(o, match.ID)] = true
		if !present[o][domain.IDKey(o, match.ID)] {
			toAdd[o] = append(toAdd[o], match.ID)
		}
		return nil
	}

	// A missing ID without a not-found marker stays eligible for the next pass.
	var lookupErr error
	attempts := 0
lookup:
	for i := range kept {
		for _, o := range platforms {
			p := domain.Other(o)
			t := &kept[i]
			if !active[o] || t.PlatformID(o) != "" || t.PlatformID(p) == "" || slices.Contains(t.NotFound, o) {
				continue
			}
			if attempts >= lookupBatch {
				break lookup
			}
			attempts++
			if err := counterpart(t, o, t.Remote(p)); err != nil {
				lookupErr = err
				break lookup
			}
		}
	}
	cancel()

	for _, p := range platforms {
		id := pl.PlatformID(p)
		if len(toRemove[p]) > 0 {
			if err := s.providers[p].RemoveTracks(ctx, id, toRemove[p]); err != nil {
				return errors.Join(lookupErr, fmt.Errorf("remove on %s: %w", p, err))
			}
		}
		if len(toAdd[p]) > 0 {
			if err := s.providers[p].AddTracks(ctx, id, toAdd[p]); err != nil {
				return errors.Join(lookupErr, fmt.Errorf("add on %s: %w", p, err))
			}
		}
		if len(toAdd[p])+len(toRemove[p]) > 0 {
			log.Info().Str("playlist", pl.Name).Str("platform", string(p)).
				Int("added", len(toAdd[p])).Int("removed", len(toRemove[p])).Msg("playlist updated")
		}
	}

	if err := s.updatePlaylist(pl.ID, func(pl *domain.Playlist) { pl.Tracks = kept }); err != nil {
		return errors.Join(lookupErr, err)
	}
	pending := 0
	for _, t := range kept {
		for _, p := range platforms {
			if active[p] && t.PlatformID(p) == "" && !slices.Contains(t.NotFound, p) {
				pending++
			}
		}
	}
	log.Info().Str("playlist", pl.Name).Int("tracks", len(kept)).
		Int("lookups", attempts).Int("pendingLookups", pending).Msg("playlist sync progress")
	return lookupErr
}

// matcherVersion is bumped whenever track matching improves, so that tracks previously
// not found on a platform are looked up again.
const matcherVersion = 4

func (s *Service) resetNotFound() error {
	if s.store.View().MatcherVersion >= matcherVersion {
		return nil
	}
	return s.store.Update(func(st *domain.State) error {
		for i := range st.Playlists {
			for j := range st.Playlists[i].Tracks {
				st.Playlists[i].Tracks[j].NotFound = nil
			}
		}
		st.MatcherVersion = matcherVersion
		return nil
	})
}

// mergeHalves joins entries of the same song that are linked on only one platform each,
// e.g. "Splean" on Spotify and "Сплин" on Yandex matched separately before a matcher upgrade.
func mergeHalves(tracks []domain.Track) []domain.Track {
	for i := 0; i < len(tracks); i++ {
		a := &tracks[i]
		for _, p := range platforms {
			o := domain.Other(p)
			if a.PlatformID(p) == "" || a.PlatformID(o) != "" {
				continue
			}
			j := slices.IndexFunc(tracks, func(b domain.Track) bool {
				return b.PlatformID(o) != "" && b.PlatformID(p) == "" && b.Remote(o).Matches(a.Remote(p))
			})
			if j < 0 {
				continue
			}
			a.SetPlatformID(o, tracks[j].PlatformID(o))
			a.NotFound = nil
			tracks = slices.Delete(tracks, j, j+1)
			if j < i {
				i--
				a = &tracks[i]
			}
		}
	}
	return tracks
}
