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
	err := s.sync(ctx)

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
	// A partial linking failure must not block syncing of the other playlists.
	var errs []error
	if err := s.linkPlaylists(ctx); err != nil {
		errs = append(errs, fmt.Errorf("link playlists: %w", err))
	}

	for _, pl := range s.store.View().Playlists {
		if err := s.syncPlaylist(ctx, pl); err != nil {
			errs = append(errs, fmt.Errorf("playlist %q: %w", pl.Name, err))
		}
	}
	return errors.Join(errs...)
}

// linkPlaylists pairs playlists across platforms by name and creates the missing counterparts
// for playlists seen for the first time. Playlists deleted on a platform are deleted on the other one.
func (s *Service) linkPlaylists(ctx context.Context) error {
	remote := make(map[domain.Platform][]domain.RemotePlaylist, len(platforms))
	for _, p := range platforms {
		list, err := s.providers[p].Playlists(ctx)
		if err != nil {
			return err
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

	// Each fresh playlist misses exactly one side. Successfully linked ones are saved even if
	// another creation fails, so a retry never creates the same playlist twice.
	linked := make([]domain.Playlist, 0, len(fresh))
	for _, pl := range fresh {
		missing := domain.Spotify
		if pl.YandexID == "" {
			missing = domain.Yandex
		}
		created, err := s.providers[missing].CreatePlaylist(ctx, pl.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("create %q on %s: %w", pl.Name, missing, err))
			continue
		}
		log.Info().Str("playlist", pl.Name).Str("platform", string(missing)).Msg("playlist created")
		pl.SetPlatformID(missing, created.ID)
		linked = append(linked, pl)
	}

	if err := s.store.Update(func(state *domain.State) error {
		state.Playlists = append(playlists, linked...)
		return nil
	}); err != nil {
		return err
	}
	return errors.Join(errs...)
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

	// counterpart links t to the same song on platform o: an unlinked track already in the
	// playlist, or a search result that is then added to the playlist.
	counterpart := func(t *domain.Track, o domain.Platform, r domain.RemoteTrack) error {
		if idx := slices.IndexFunc(current[o], func(x domain.RemoteTrack) bool {
			return !known[o][domain.IDKey(o, x.ID)] && x.Matches(r)
		}); idx >= 0 {
			t.SetPlatformID(o, current[o][idx].ID)
			known[o][domain.IDKey(o, current[o][idx].ID)] = true
			return nil
		}

		match, err := domain.FindMatch(ctx, s.providers[o], r, func(id string) bool { return known[o][domain.IDKey(o, id)] })
		if err != nil {
			return fmt.Errorf("search on %s: %w", o, err)
		}
		if match == nil || known[o][domain.IDKey(o, match.ID)] {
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

	// Additions: tracks on a platform that are not in the snapshot.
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
			if active[o] {
				if err := counterpart(&t, o, r); err != nil {
					return err
				}
			}
			kept = append(kept, t)
		}
	}

	kept = mergeHalves(kept)

	// Tracks missing on a platform without a failed lookup (e.g. after a matcher upgrade) are looked up again.
	for i := range kept {
		for _, o := range platforms {
			p := domain.Other(o)
			t := &kept[i]
			if !active[o] || t.PlatformID(o) != "" || t.PlatformID(p) == "" || slices.Contains(t.NotFound, o) {
				continue
			}
			if err := counterpart(t, o, t.Remote(p)); err != nil {
				return err
			}
		}
	}

	for _, p := range platforms {
		id := pl.PlatformID(p)
		if len(toRemove[p]) > 0 {
			if err := s.providers[p].RemoveTracks(ctx, id, toRemove[p]); err != nil {
				return fmt.Errorf("remove on %s: %w", p, err)
			}
		}
		if len(toAdd[p]) > 0 {
			if err := s.providers[p].AddTracks(ctx, id, toAdd[p]); err != nil {
				return fmt.Errorf("add on %s: %w", p, err)
			}
		}
		if len(toAdd[p])+len(toRemove[p]) > 0 {
			log.Info().Str("playlist", pl.Name).Str("platform", string(p)).
				Int("added", len(toAdd[p])).Int("removed", len(toRemove[p])).Msg("playlist updated")
		}
	}

	return s.store.Update(func(st *domain.State) error {
		for i := range st.Playlists {
			if st.Playlists[i].ID == pl.ID {
				st.Playlists[i].Tracks = kept
			}
		}
		return nil
	})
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
