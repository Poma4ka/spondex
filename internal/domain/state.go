package domain

import "time"

// Track is a song inside a synced playlist with its ids on each platform.
// An empty id means the track is absent on that platform.
type Track struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artists    []string `json:"artists"`
	DurationMs int      `json:"durationMs"`
	SpotifyID  string   `json:"spotifyId,omitempty"`
	YandexID   string   `json:"yandexId,omitempty"`
	// NotFound lists platforms where the track was searched for and not found.
	NotFound []Platform `json:"notFound,omitempty"`
}

func (t *Track) PlatformID(p Platform) string {
	if p == Spotify {
		return t.SpotifyID
	}
	return t.YandexID
}

func (t *Track) SetPlatformID(p Platform, id string) {
	if p == Spotify {
		t.SpotifyID = id
	} else {
		t.YandexID = id
	}
}

func (t *Track) MarkNotFound(p Platform) {
	for _, x := range t.NotFound {
		if x == p {
			return
		}
	}
	t.NotFound = append(t.NotFound, p)
}

func (t *Track) Remote(p Platform) RemoteTrack {
	return RemoteTrack{ID: t.PlatformID(p), Title: t.Title, Artists: t.Artists, DurationMs: t.DurationMs}
}

// Playlist is a linked pair of playlists. Tracks is the snapshot from the last sync,
// used as the base for detecting additions and removals on each platform.
type Playlist struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SpotifyID string `json:"spotifyId,omitempty"`
	YandexID  string `json:"yandexId,omitempty"`
	// Tracks is the snapshot of the last sync; nil until the first merge of the pair.
	Tracks []Track `json:"tracks"`
	// Missing marks a pair whose playlist was absent on a platform in the previous pass;
	// the deletion is propagated only when the absence is confirmed by the next pass.
	Missing bool `json:"missing,omitempty"`
}

func (p *Playlist) PlatformID(pl Platform) string {
	if pl == Spotify {
		return p.SpotifyID
	}
	return p.YandexID
}

func (p *Playlist) SetPlatformID(pl Platform, id string) {
	if pl == Spotify {
		p.SpotifyID = id
	} else {
		p.YandexID = id
	}
}

// SpotifyApp holds credentials of the user's Spotify developer app.
type SpotifyApp struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

// OAuthToken is an access token with an optional refresh token.
type OAuthToken struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	Expiry       time.Time `json:"expiry"`
}

type State struct {
	SpotifyApp     *SpotifyApp `json:"spotifyApp,omitempty"`
	Spotify        *OAuthToken `json:"spotify,omitempty"`
	Yandex         *OAuthToken `json:"yandex,omitempty"`
	Playlists      []Playlist  `json:"playlists"`
	LastSync       time.Time   `json:"lastSync"`
	LastError      string      `json:"lastError,omitempty"`
	MatcherVersion int         `json:"matcherVersion,omitempty"`
}

func Other(p Platform) Platform {
	if p == Spotify {
		return Yandex
	}
	return Spotify
}
