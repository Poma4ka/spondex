package domain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

var ErrUnauthorized = errors.New("platform is not authorized")

// Provider is a music platform that stores playlists.
type Provider interface {
	Platform() Platform
	Authorized() bool
	Playlists(ctx context.Context) ([]RemotePlaylist, error)
	PlaylistTracks(ctx context.Context, playlistID string) ([]RemoteTrack, error)
	CreatePlaylist(ctx context.Context, name string) (RemotePlaylist, error)
	DeletePlaylist(ctx context.Context, playlistID string) error
	AddTracks(ctx context.Context, playlistID string, trackIDs []string) error
	RemoveTracks(ctx context.Context, playlistID string, trackIDs []string) error
	Search(ctx context.Context, query string, limit int) ([]RemoteTrack, error)
}

// FindMatch searches the provider for the same song as t and picks the closest duration.
// Fallback queries cover platforms that write the artist or the whole track in another script.
// Candidates for which taken reports true are skipped, so a second release of a song in the
// same playlist links to another release on the other platform; taken may be nil. When nothing
// is returned, excluded reports whether a matching candidate was skipped as taken: such a miss
// is specific to the playlist, not a proof that the song is absent on the platform.
func FindMatch(ctx context.Context, p Provider, t RemoteTrack, taken func(id string) bool) (match *RemoteTrack, excluded bool, err error) {
	var queries []string
	for _, q := range []string{t.SearchQuery(), NormalizeTitle(t.Title), Transliterate(t.SearchQuery())} {
		if !slices.Contains(queries, q) {
			queries = append(queries, q)
		}
	}

	for _, q := range queries {
		results, err := p.Search(ctx, q, 10)
		if err != nil {
			return nil, excluded, err
		}
		var best *RemoteTrack
		var bestDelta time.Duration
		for _, r := range results {
			if !r.Matches(t) {
				continue
			}
			if taken != nil && taken(r.ID) {
				excluded = true
				continue
			}
			if delta, _ := r.durationDelta(t); best == nil || delta < bestDelta {
				best, bestDelta = &r, delta
			}
		}
		if best != nil {
			return best, false, nil
		}
	}
	return nil, excluded, nil
}

// LikedID is the pseudo playlist id of the user's liked tracks ("Liked Songs" / "Мне нравится").
// Providers expose liked tracks as a playlist with this id, so they are synced like any other playlist.
const (
	LikedID   = "liked"
	LikedName = "Мне нравится"
)

// RateLimitError reports that a platform rejects requests until Until.
// It is a temporary condition, not a failure: callers postpone the work instead of reporting it.
type RateLimitError struct {
	Platform Platform
	Until    time.Time
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("%s rate limit until %s", e.Platform, e.Until.Format(time.RFC3339))
}
