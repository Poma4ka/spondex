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
	syncTimeout = 2 * time.Minute
	// lookupTimeout bounds one track lookup, so a hung search cannot take the whole pass.
	lookupTimeout = 30 * time.Second
	// lookupBatch is the number of track lookups per platform in one pass. Each lookup makes up to
	// three search requests; bursts get the app banned by Spotify for hours.
	lookupBatch = 20
	// followUpDelay is the pause before the next pass while lookups are still pending.
	followUpDelay = time.Minute
)

// lookupBudget is the number of lookups left per platform in the current pass.
type lookupBudget map[domain.Platform]int

func newLookupBudget() lookupBudget {
	return lookupBudget{domain.Spotify: lookupBatch, domain.Yandex: lookupBatch}
}

// Sync reconciles all playlists on both platforms.
//
// Every linked playlist keeps a snapshot of tracks from the previous sync. A track missing from
// a platform compared to the snapshot was removed there and is removed from the other platform;
// a track absent from the snapshot was added and is copied to the other platform. On the first run
// the snapshot is empty, so both platforms are merged.
//
// It returns the number of track lookups left for the following passes.
func (s *Service) Sync(ctx context.Context) (int, error) {
	if !s.ready() {
		return 0, ErrNotReady
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncing.Store(true)
	defer s.syncing.Store(false)

	started := time.Now()
	log.Info().Msg("sync started")
	pass, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	pending, err := s.sync(pass)
	// A rate limit is shown as a separate notice; the postponed work continues once it is over.
	err = dropRateLimits(err)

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
	log.Info().Dur("took", time.Since(started)).Int("pendingLookups", pending).AnErr("error", err).Msg("sync finished")
	return pending, err
}

func (s *Service) sync(ctx context.Context) (int, error) {
	if err := s.resetNotFound(); err != nil {
		return 0, err
	}
	var errs []error
	playlists, err := s.linkPlaylists(ctx)
	if err != nil {
		errs = append(errs, fmt.Errorf("link playlists: %w", err))
	}

	budget := newLookupBudget()
	links := newLinkIndex(s.store.View().Playlists)
	pending := 0
	for _, pl := range playlists {
		if ctx.Err() != nil {
			break
		}
		left, err := s.syncPlaylist(ctx, pl, budget, links)
		pending += left
		if err != nil {
			errs = append(errs, fmt.Errorf("playlist %q: %w", pl.Name, err))
		}
	}
	return pending, errors.Join(append(errs, ctx.Err())...)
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
	if err := checkListings(st.Playlists, exists); err != nil {
		return nil, err
	}

	var (
		playlists []domain.Playlist
		ready     []domain.Playlist
		errs      []error
		// carried keeps snapshots of broken links per remote playlist, for the re-created pairs.
		carried = map[domain.Platform]map[string][]domain.Track{domain.Spotify: {}, domain.Yandex: {}}
	)
	for _, pl := range st.Playlists {
		// Liked tracks paired with a regular playlist is a broken link left by an older version:
		// it is dropped without deleting anything, so both sides are paired again below.
		if (pl.SpotifyID == domain.LikedID) != (pl.YandexID == domain.LikedID) {
			log.Warn().Str("playlist", pl.Name).Msg("unlinking liked tracks paired with a regular playlist")
			for _, p := range platforms {
				if id := pl.PlatformID(p); id != "" {
					carried[p][id] = sideOf(pl.Tracks, p)
				}
			}
			continue
		}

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
			pl.Missing = false
			playlists = append(playlists, pl)
			ready = append(ready, pl)
			continue
		}

		switch {
		case pl.Missing:
			// Absent for the second pass in a row, or a deletion requested in the UI: delete below.
		case pl.Tracks == nil:
			// Never merged: the remaining side may hold tracks that exist nowhere else, so it is
			// unlinked rather than deleted and paired again as a new playlist.
			log.Warn().Str("playlist", pl.Name).Msg("unlinking a playlist removed before its first sync")
			for _, p := range platforms {
				delete(known[p], pl.PlatformID(p))
			}
			continue
		default:
			// A glitch in a single listing must never delete a playlist: confirm on the next pass.
			log.Info().Str("playlist", pl.Name).Msg("playlist missing on a platform, deletion pending")
			pl.Missing = true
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
			fresh = append(fresh, domain.Playlist{
				ID: newID(), Name: sp.Name, SpotifyID: sp.ID, Tracks: carried[domain.Spotify][sp.ID],
			})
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
			if side := carried[domain.Yandex][yp.ID]; side != nil {
				fresh[idx].Tracks = append(slices.Clip(fresh[idx].Tracks), side...)
			}
			continue
		}
		fresh = append(fresh, domain.Playlist{
			ID: newID(), Name: yp.Name, YandexID: yp.ID, Tracks: carried[domain.Yandex][yp.ID],
		})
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

// syncPlaylist reconciles one playlist and returns the number of lookups left for later passes.
func (s *Service) syncPlaylist(ctx context.Context, pl domain.Playlist, budget lookupBudget, links linkIndex) (int, error) {
	active := map[domain.Platform]bool{}
	current := map[domain.Platform][]domain.RemoteTrack{}
	present := map[domain.Platform]map[string]bool{}
	unreadable := map[domain.Platform]int{}
	for _, p := range platforms {
		present[p] = map[string]bool{}
		id := pl.PlatformID(p)
		if id == "" {
			continue
		}
		tracks, err := s.providers[p].PlaylistTracks(ctx, id)
		if err != nil {
			return 0, err
		}
		active[p] = true
		for _, t := range tracks {
			if t.ID == "" {
				unreadable[p]++
				continue
			}
			current[p] = append(current[p], t)
			present[p][domain.IDKey(p, t.ID)] = true
		}
	}

	toAdd := map[domain.Platform][]string{}
	toRemove := map[domain.Platform][]string{}

	// Removals: a snapshot track that disappeared from any platform is removed everywhere.
	// While a platform returns entries it cannot read, a missing track may be one of them,
	// so removals from that platform wait until the listing is complete again.
	kept := make([]domain.Track, 0, len(pl.Tracks))
	var removedTracks []domain.Track
	postponed := 0
	for _, t := range pl.Tracks {
		removed := false
		for _, p := range platforms {
			id := t.PlatformID(p)
			if active[p] && id != "" && !present[p][domain.IDKey(p, id)] {
				if unreadable[p] > 0 {
					postponed++
					continue
				}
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

	if postponed > 0 {
		log.Warn().Str("playlist", pl.Name).Int("unreadableSpotify", unreadable[domain.Spotify]).
			Int("unreadableYandex", unreadable[domain.Yandex]).Int("postponed", postponed).
			Msg("platform returned unreadable entries, removals postponed")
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
			return 0, err
		}
	}

	// Only after the checkpoint: a reused link is stored as soon as its write to the platform succeeds.
	kept = reuseLinks(kept, removedTracks, links, active, present, known, toAdd)

	counterpart := func(t *domain.Track, o domain.Platform, r domain.RemoteTrack) error {
		p := domain.Other(o)
		lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
		defer cancel()
		match, excluded, err := domain.FindMatch(lookupCtx, s.providers[o], r, func(id string) bool { return known[o][domain.IDKey(o, id)] })
		if err != nil {
			return fmt.Errorf("search on %s: %w", o, err)
		}
		if match == nil {
			t.MarkNotFound(o)
			if !excluded {
				links.remember(p, t.PlatformID(p), linkInfo{notFound: true})
			}
			return nil
		}
		t.SetPlatformID(o, match.ID)
		links.rememberLink(p, t.PlatformID(p), o, match.ID)
		known[o][domain.IDKey(o, match.ID)] = true
		if !present[o][domain.IDKey(o, match.ID)] {
			toAdd[o] = append(toAdd[o], match.ID)
		}
		return nil
	}

	// A missing ID without a not-found marker stays eligible for the next pass.
	var lookupErr error
	attempts := 0
	for i := range kept {
		for _, o := range platforms {
			p := domain.Other(o)
			t := &kept[i]
			if !active[o] || t.PlatformID(o) != "" || t.PlatformID(p) == "" || slices.Contains(t.NotFound, o) {
				continue
			}
			if budget[o] <= 0 || ctx.Err() != nil {
				continue
			}
			budget[o]--
			attempts++
			err := counterpart(t, o, t.Remote(p))
			var limited *domain.RateLimitError
			switch {
			case errors.As(err, &limited):
				// Postponed, not failed: the lookup is retried once the limit is over.
				budget[o] = 0
			case err != nil:
				budget[o] = 0
				lookupErr = errors.Join(lookupErr, err)
			}
		}
	}

	// Writes. A link is stored only once its track is on both platforms; links of failed adds are
	// reverted, and removals that failed stay in the snapshot so they are retried.
	errs := []error{lookupErr}
	removalsFailed := false
	failed := map[domain.Platform]map[string]addFailure{}
	for _, p := range platforms {
		id := pl.PlatformID(p)
		if len(toRemove[p]) > 0 {
			if err := s.providers[p].RemoveTracks(ctx, id, toRemove[p]); err != nil {
				removalsFailed = true
				errs = append(errs, fmt.Errorf("remove on %s: %w", p, err))
			}
		}
		added := len(toAdd[p])
		if added > 0 {
			var err error
			failed[p], err = s.addTracks(ctx, p, id, toAdd[p])
			added -= len(failed[p])
			if err != nil {
				errs = append(errs, fmt.Errorf("add on %s: %w", p, err))
			}
		}
		if added+len(toRemove[p]) > 0 {
			log.Info().Str("playlist", pl.Name).Str("platform", string(p)).
				Int("added", added).Int("removed", len(toRemove[p])).Msg("playlist updated")
		}
	}

	for i := range kept {
		for p, ids := range failed {
			id := kept[i].PlatformID(p)
			if id == "" {
				continue
			}
			switch ids[domain.IDKey(p, id)] {
			case addRejected:
				kept[i].SetPlatformID(p, "")
				kept[i].MarkNotFound(p)
			case addPostponed:
				kept[i].SetPlatformID(p, "")
			}
		}
	}
	final := kept
	if removalsFailed {
		final = slices.Concat(kept, removedTracks)
	}
	if err := s.updatePlaylist(pl.ID, func(pl *domain.Playlist) { pl.Tracks = final }); err != nil {
		return 0, errors.Join(append(errs, err)...)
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
		Int("lookups", attempts).Int("pendingLookups", pending).Msg("playlist synced")
	return pending, errors.Join(errs...)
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

// minLinkedForCheck is the number of linked playlists from which an empty listing is suspicious.
const minLinkedForCheck = 2

// checkListings refuses a pass in which a platform lists none of the playlists linked before.
// A broken or changed API response is far more likely than the user deleting them all at once,
// and acting on it would delete every playlist on the other platform.
func checkListings(playlists []domain.Playlist, exists map[domain.Platform]map[string]bool) error {
	for _, p := range platforms {
		linked, listed := 0, 0
		for _, pl := range playlists {
			id := pl.PlatformID(p)
			if id == "" || id == domain.LikedID {
				continue
			}
			linked++
			if exists[p][id] {
				listed++
			}
		}
		if linked >= minLinkedForCheck && listed == 0 {
			return fmt.Errorf("%s listed none of %d linked playlists, nothing is changed in this pass", p, linked)
		}
	}
	return nil
}

// sideOf returns the tracks of a snapshot present on platform p, unlinked from the other platform.
func sideOf(tracks []domain.Track, p domain.Platform) []domain.Track {
	var side []domain.Track
	for _, t := range tracks {
		if t.PlatformID(p) == "" {
			continue
		}
		t.SetPlatformID(domain.Other(p), "")
		t.NotFound = nil
		side = append(side, t)
	}
	return side
}

type addFailure int

const (
	// addPostponed: the platform was unavailable or rate limited; the add is retried later.
	addPostponed addFailure = iota + 1
	// addRejected: the platform refused this particular track; it is not retried.
	addRejected
)

// addTracks adds ids to a playlist and reports the ids that were not added, keyed by IDKey.
// A refused batch is retried one track at a time, so a single bad id does not block the rest;
// tracks refused while others succeed are rejected, a failure of every track is postponed.
func (s *Service) addTracks(ctx context.Context, p domain.Platform, playlistID string, ids []string) (map[string]addFailure, error) {
	err := s.providers[p].AddTracks(ctx, playlistID, ids)
	if err == nil {
		return nil, nil
	}
	failed := make(map[string]addFailure, len(ids))
	var limited *domain.RateLimitError
	// Larger batches are split into several requests, some of which may have succeeded:
	// retrying them one by one would add duplicates.
	if errors.As(err, &limited) || len(ids) == 1 || len(ids) > maxSingleAddBatch || ctx.Err() != nil {
		for _, id := range ids {
			failed[domain.IDKey(p, id)] = addPostponed
		}
		return failed, err
	}

	var errs []error
	for i, id := range ids {
		if err := s.providers[p].AddTracks(ctx, playlistID, []string{id}); err != nil {
			failed[domain.IDKey(p, id)] = addRejected
			errs = append(errs, err)
			if errors.As(err, &limited) || ctx.Err() != nil {
				for _, rest := range ids[i:] {
					failed[domain.IDKey(p, rest)] = addPostponed
				}
				break
			}
		}
	}
	if len(failed) == len(ids) {
		for key := range failed {
			failed[key] = addPostponed
		}
	}
	if len(failed) == 0 {
		return nil, nil
	}
	for key, reason := range failed {
		if reason == addRejected {
			log.Warn().Str("platform", string(p)).Str("track", key).Msg("platform refused a track, marked as not found")
		}
	}
	return failed, errors.Join(errs...)
}

// maxSingleAddBatch is the largest batch every platform adds in a single request.
const maxSingleAddBatch = 100

// dropRateLimits removes rate limit errors: they mean postponed work, not a failure.
func dropRateLimits(err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var rest []error
		for _, e := range joined.Unwrap() {
			if e = dropRateLimits(e); e != nil {
				rest = append(rest, e)
			}
		}
		return errors.Join(rest...)
	}
	var limited *domain.RateLimitError
	if errors.As(err, &limited) {
		return nil
	}
	return err
}
