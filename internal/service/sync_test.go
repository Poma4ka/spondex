package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"spondex/internal/domain"
	"spondex/internal/storage"
)

func TestLinkPlaylistsKeepsExistingPairs(t *testing.T) {
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName},
		{ID: "sp-road", Name: "Road"},
	}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName},
		{ID: "1001", Name: "Road"},
		{ID: "1002", Name: "Yandex only"},
	}}
	s := newTestSyncService(t, spotify, yandex)

	for range 2 {
		linked, err := s.linkPlaylists(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(linked) != 3 || !slices.ContainsFunc(linked, func(p domain.Playlist) bool {
			return p.SpotifyID == "sp-road" && p.YandexID == "1001"
		}) || !slices.ContainsFunc(linked, func(p domain.Playlist) bool {
			return p.SpotifyID == domain.LikedID && p.YandexID == domain.LikedID
		}) {
			t.Fatalf("unexpected linked playlists: %+v", linked)
		}
	}
	if !slices.Equal(spotify.created, []string{"Yandex only"}) || len(yandex.created) != 0 {
		t.Fatalf("created Spotify %v and Yandex %v", spotify.created, yandex.created)
	}
}

func TestSyncPlaylistContinuesPendingLookupsOnNextPass(t *testing.T) {
	spotify := &syncProvider{}
	yandex := &syncProvider{}
	for i := range lookupBatch + 1 {
		yandex.tracks = append(yandex.tracks, domain.RemoteTrack{
			ID: fmt.Sprint(i + 1), Title: fmt.Sprintf("Track %d", i),
		})
	}
	s := newTestSyncService(t, spotify, yandex)
	pl := storeTestPlaylist(t, s)

	if err := s.syncPlaylist(t.Context(), pl); err != nil {
		t.Fatal(err)
	}
	first := s.store.View().Playlists[0]
	if got := len(first.Tracks); got != lookupBatch+1 {
		t.Fatalf("first pass saved %d tracks; want %d", got, lookupBatch+1)
	}
	if spotify.searches != lookupBatch || len(first.Tracks[lookupBatch].NotFound) != 0 {
		t.Fatalf("first pass did %d lookups; last track = %+v", spotify.searches, first.Tracks[lookupBatch])
	}

	if err := s.syncPlaylist(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	last := s.store.View().Playlists[0].Tracks[lookupBatch]
	if spotify.searches != lookupBatch+1 || !slices.Contains(last.NotFound, domain.Spotify) {
		t.Fatalf("two passes did %d lookups; last track = %+v", spotify.searches, last)
	}
}

func TestSyncPlaylistKeepsObservedTracksOnSearchError(t *testing.T) {
	spotify := &syncProvider{searchErr: context.DeadlineExceeded}
	yandex := &syncProvider{tracks: []domain.RemoteTrack{{ID: "1", Title: "Song"}}}
	s := newTestSyncService(t, spotify, yandex)
	pl := storeTestPlaylist(t, s)

	if err := s.syncPlaylist(t.Context(), pl); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("sync error = %v; want deadline exceeded", err)
	}
	tracks := s.store.View().Playlists[0].Tracks
	if len(tracks) != 1 || tracks[0].YandexID != "1" || len(tracks[0].NotFound) != 0 {
		t.Fatalf("unexpected stored tracks: %+v", tracks)
	}
}

func newTestSyncService(t *testing.T, spotify, yandex *syncProvider) *Service {
	t.Helper()
	store, err := storage.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Service{store: store, providers: map[domain.Platform]domain.Provider{
		domain.Spotify: spotify, domain.Yandex: yandex,
	}}
}

func storeTestPlaylist(t *testing.T, s *Service) domain.Playlist {
	t.Helper()
	pl := domain.Playlist{ID: "local", Name: "Test playlist", SpotifyID: "sp", YandexID: "1001"}
	if err := s.store.Update(func(st *domain.State) error {
		st.Playlists = []domain.Playlist{pl}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return pl
}

type syncProvider struct {
	domain.Provider
	playlists []domain.RemotePlaylist
	tracks    []domain.RemoteTrack
	created   []string
	searches  int
	searchErr error
}

func (p *syncProvider) Playlists(context.Context) ([]domain.RemotePlaylist, error) {
	return p.playlists, nil
}

func (p *syncProvider) CreatePlaylist(_ context.Context, name string) (domain.RemotePlaylist, error) {
	p.created = append(p.created, name)
	pl := domain.RemotePlaylist{ID: fmt.Sprintf("new-%d", len(p.created)), Name: name}
	p.playlists = append(p.playlists, pl)
	return pl, nil
}

func (p *syncProvider) PlaylistTracks(context.Context, string) ([]domain.RemoteTrack, error) {
	return p.tracks, nil
}

func (p *syncProvider) Search(context.Context, string, int) ([]domain.RemoteTrack, error) {
	p.searches++
	return nil, p.searchErr
}
