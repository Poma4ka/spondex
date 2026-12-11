package service

import (
	"context"
	"slices"
	"testing"

	"spondex/internal/domain"
)

func TestSharedTrackIsSearchedOnce(t *testing.T) {
	song := domain.RemoteTrack{ID: "y1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}
	spotify := &linkProvider{results: []domain.RemoteTrack{{ID: "s1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{"ya": {song}, "yb": {song}}}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya"},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})

	if _, err := s.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if spotify.searches != 1 {
		t.Fatalf("made %d searches for one song in two playlists; want 1", spotify.searches)
	}
	for _, id := range []string{"sa", "sb"} {
		if !slices.Equal(spotify.added[id], []string{"s1"}) {
			t.Fatalf("Spotify playlist %s got %v; want [s1]", id, spotify.added[id])
		}
	}
}

func TestNotFoundIsReusedAcrossPlaylists(t *testing.T) {
	song := domain.RemoteTrack{ID: "y1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}
	spotify := &linkProvider{}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{"ya": {song}, "yb": {song}}}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya"},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})

	if _, err := s.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	afterFirst := spotify.searches
	for _, pl := range s.store.View().Playlists {
		if len(pl.Tracks) != 1 || !slices.Contains(pl.Tracks[0].NotFound, domain.Spotify) {
			t.Fatalf("playlist %s: %+v", pl.Name, pl.Tracks)
		}
	}
	if afterFirst == 0 || afterFirst > 3 {
		t.Fatalf("made %d searches; want the queries of a single lookup", afterFirst)
	}
}

func TestDuplicateReleaseDoesNotPoisonOtherPlaylists(t *testing.T) {
	first := domain.RemoteTrack{ID: "y1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}
	second := domain.RemoteTrack{ID: "y2", Title: "Song", Artists: []string{"Artist"}, DurationMs: 201_000}
	spotify := &linkProvider{results: []domain.RemoteTrack{{ID: "s1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{"ya": {first, second}, "yb": {second}}}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya"},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})

	if _, err := s.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, _ := s.Playlist("b")
	if len(b.Tracks) != 1 || b.Tracks[0].SpotifyID != "s1" {
		t.Fatalf("the only release in B is not linked: %+v", b.Tracks)
	}
}

func TestReuseJoinsUnmatchedHalves(t *testing.T) {
	spotify := &linkProvider{tracks: map[string][]domain.RemoteTrack{
		"sb": {{ID: "s1", Title: "Strawberry on Ice", Artists: []string{"Krematorij"}, DurationMs: 189_000}},
	}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{
		"yb": {{ID: "y1", Title: "Клубника со льдом", Artists: []string{"Крематорий"}, DurationMs: 189_000}},
	}}
	linked := domain.Track{ID: "t", Title: "Клубника со льдом", Artists: []string{"Крематорий"}, SpotifyID: "s1", YandexID: "y1"}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya", Tracks: []domain.Track{linked}},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})
	spotify.tracks["sa"] = []domain.RemoteTrack{{ID: "s1", Title: "Strawberry on Ice", Artists: []string{"Krematorij"}}}
	yandex.tracks["ya"] = []domain.RemoteTrack{{ID: "y1", Title: "Клубника со льдом", Artists: []string{"Крематорий"}}}

	if _, err := s.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, _ := s.Playlist("b")
	if len(b.Tracks) != 1 || b.Tracks[0].SpotifyID != "s1" || b.Tracks[0].YandexID != "y1" {
		t.Fatalf("halves are not joined: %+v", b.Tracks)
	}
	if spotify.searches+yandex.searches != 0 || len(spotify.added)+len(yandex.added) != 0 {
		t.Fatalf("searches %d/%d, added %v/%v; want none", spotify.searches, yandex.searches, spotify.added, yandex.added)
	}
}

func TestReuseSkipsCounterpartBeingRemoved(t *testing.T) {
	removedOnYandex := domain.Track{ID: "old", Title: "Old", Artists: []string{"X"}, SpotifyID: "s1", YandexID: "y9"}
	spotify := &linkProvider{tracks: map[string][]domain.RemoteTrack{
		"sb": {{ID: "s1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}},
	}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{
		"yb": {{ID: "y1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}},
	}}
	links := linkIndex{domain.Spotify: {}, domain.Yandex: {}}
	links.rememberLink(domain.Yandex, "y1", domain.Spotify, "s1")
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb", Tracks: []domain.Track{removedOnYandex}})
	pl, _ := s.Playlist("b")

	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), links); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(spotify.removed["sb"], []string{"s1"}) {
		t.Fatalf("Spotify removals %v; want [s1]", spotify.removed)
	}
	b, _ := s.Playlist("b")
	if slices.ContainsFunc(b.Tracks, func(x domain.Track) bool { return x.SpotifyID == "s1" }) {
		t.Fatalf("a track is linked to the removed counterpart: %+v", b.Tracks)
	}
}

func newLinkTestService(t *testing.T, spotify, yandex *linkProvider, playlists ...domain.Playlist) *Service {
	t.Helper()
	s := newTestSyncService(t, nil, nil)
	s.providers = map[domain.Platform]domain.Provider{domain.Spotify: spotify, domain.Yandex: yandex}
	for _, pl := range playlists {
		spotify.playlists = append(spotify.playlists, domain.RemotePlaylist{ID: pl.SpotifyID, Name: pl.Name})
		yandex.playlists = append(yandex.playlists, domain.RemotePlaylist{ID: pl.YandexID, Name: pl.Name})
	}
	storePlaylists(t, s, playlists...)
	return s
}

// linkProvider serves tracks per playlist and records searches and writes.
type linkProvider struct {
	domain.Provider
	playlists []domain.RemotePlaylist
	tracks    map[string][]domain.RemoteTrack
	results   []domain.RemoteTrack
	searches  int
	added     map[string][]string
	removed   map[string][]string
}

func (p *linkProvider) Playlists(context.Context) ([]domain.RemotePlaylist, error) {
	return p.playlists, nil
}

func (p *linkProvider) PlaylistTracks(_ context.Context, id string) ([]domain.RemoteTrack, error) {
	return p.tracks[id], nil
}

func (p *linkProvider) Search(context.Context, string, int) ([]domain.RemoteTrack, error) {
	p.searches++
	return p.results, nil
}

func (p *linkProvider) AddTracks(_ context.Context, id string, ids []string) error {
	if p.added == nil {
		p.added = map[string][]string{}
	}
	p.added[id] = append(p.added[id], ids...)
	return nil
}

func (p *linkProvider) RemoveTracks(_ context.Context, id string, ids []string) error {
	if p.removed == nil {
		p.removed = map[string][]string{}
	}
	p.removed[id] = append(p.removed[id], ids...)
	return nil
}
