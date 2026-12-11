package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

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
		if len(linked) != 3 || !hasPair(linked, "sp-road", "1001") || !hasPair(linked, domain.LikedID, domain.LikedID) {
			t.Fatalf("unexpected linked playlists: %+v", linked)
		}
	}
	if !slices.Equal(spotify.created, []string{"Yandex only"}) || len(yandex.created) != 0 {
		t.Fatalf("created Spotify %v and Yandex %v", spotify.created, yandex.created)
	}
}

func TestLinkPlaylistsRepairsLikedPairedWithRegularPlaylist(t *testing.T) {
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName},
		{ID: "sp-bogus", Name: domain.LikedName},
	}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName},
	}}
	s := newTestSyncService(t, spotify, yandex)
	storePlaylists(t, s, domain.Playlist{ID: "broken", Name: domain.LikedName, SpotifyID: "sp-bogus", YandexID: domain.LikedID})

	linked, err := s.linkPlaylists(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !hasPair(linked, domain.LikedID, domain.LikedID) {
		t.Fatalf("liked tracks are not paired with each other: %+v", linked)
	}
	if len(spotify.deleted)+len(yandex.deleted) != 0 {
		t.Fatalf("repair deleted playlists: Spotify %v, Yandex %v", spotify.deleted, yandex.deleted)
	}
}

func TestLinkPlaylistsPropagatesConfirmedDeletion(t *testing.T) {
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName},
		{ID: "sp-other", Name: "Other"},
	}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName},
		{ID: "1001", Name: "Road"},
		{ID: "1002", Name: "Other"},
	}}
	s := newTestSyncService(t, spotify, yandex)
	storePlaylists(t, s,
		domain.Playlist{ID: "road", Name: "Road", SpotifyID: "sp-road", YandexID: "1001", Tracks: []domain.Track{}},
		domain.Playlist{ID: "other", Name: "Other", SpotifyID: "sp-other", YandexID: "1002", Tracks: []domain.Track{}})

	// The first pass only notes the absence: a single listing may be incomplete.
	linked, err := s.linkPlaylists(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	road, _ := s.Playlist("road")
	if len(yandex.deleted) != 0 || !road.Missing || slices.ContainsFunc(linked, func(p domain.Playlist) bool { return p.ID == "road" }) {
		t.Fatalf("first pass: Yandex deleted %v, road %+v", yandex.deleted, road)
	}

	if _, err := s.linkPlaylists(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(yandex.deleted, []string{"1001"}) || len(spotify.created) != 0 {
		t.Fatalf("second pass: Yandex deleted %v, Spotify created %v", yandex.deleted, spotify.created)
	}
	if _, err := s.Playlist("road"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted playlist is still in state: %v", err)
	}
}

func TestLinkPlaylistsClearsMissingWhenPlaylistReappears(t *testing.T) {
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{{ID: "sp-road", Name: "Road"}}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{{ID: "1001", Name: "Road"}}}
	s := newTestSyncService(t, spotify, yandex)
	storePlaylists(t, s, domain.Playlist{ID: "road", Name: "Road", SpotifyID: "sp-road", YandexID: "1001", Tracks: []domain.Track{}, Missing: true})

	if _, err := s.linkPlaylists(t.Context()); err != nil {
		t.Fatal(err)
	}
	road, _ := s.Playlist("road")
	if road.Missing || len(yandex.deleted)+len(spotify.deleted) != 0 {
		t.Fatalf("road %+v, deleted %v/%v", road, spotify.deleted, yandex.deleted)
	}
}

func TestLinkPlaylistsUnlinksNeverSyncedPair(t *testing.T) {
	spotify := &syncProvider{}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{{ID: "1001", Name: "Road"}}}
	s := newTestSyncService(t, spotify, yandex)
	// No snapshot yet: the Yandex side may hold tracks that exist nowhere else.
	storePlaylists(t, s, domain.Playlist{ID: "road", Name: "Road", SpotifyID: "sp-road", YandexID: "1001"})

	linked, err := s.linkPlaylists(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(yandex.deleted) != 0 || !hasPair(linked, "new-1", "1001") {
		t.Fatalf("Yandex deleted %v, linked %+v", yandex.deleted, linked)
	}
}

func TestLinkPlaylistsRefusesEmptyListing(t *testing.T) {
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{{ID: domain.LikedID, Name: domain.LikedName}}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName}, {ID: "1001", Name: "A"}, {ID: "1002", Name: "B"},
	}}
	s := newTestSyncService(t, spotify, yandex)
	storePlaylists(t, s,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "1001", Tracks: []domain.Track{}, Missing: true},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "1002", Tracks: []domain.Track{}, Missing: true})

	if _, err := s.linkPlaylists(t.Context()); err == nil {
		t.Fatal("an empty Spotify listing was accepted")
	}
	if len(yandex.deleted) != 0 || len(s.store.View().Playlists) != 2 {
		t.Fatalf("Yandex deleted %v; state %+v", yandex.deleted, s.store.View().Playlists)
	}
}

func TestLinkPlaylistsCarriesSnapshotOfBrokenLikedLink(t *testing.T) {
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName}, {ID: "sp-x", Name: "X"},
	}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{
		{ID: domain.LikedID, Name: domain.LikedName}, {ID: "1001", Name: "X"},
	}}
	s := newTestSyncService(t, spotify, yandex)
	broken := domain.Playlist{ID: "broken", Name: "X", SpotifyID: "sp-x", YandexID: domain.LikedID, Tracks: []domain.Track{
		{ID: "t1", Title: "Song", SpotifyID: "s1", YandexID: "y1"},
	}}
	storePlaylists(t, s, broken)

	linked, err := s.linkPlaylists(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, pl := range linked {
		switch {
		case pl.SpotifyID == domain.LikedID:
			if pl.YandexID != domain.LikedID || len(pl.Tracks) != 1 || pl.Tracks[0].YandexID != "y1" || pl.Tracks[0].SpotifyID != "" {
				t.Fatalf("liked pair %+v", pl)
			}
		case pl.SpotifyID == "sp-x":
			if pl.YandexID != "1001" || len(pl.Tracks) != 1 || pl.Tracks[0].SpotifyID != "s1" || pl.Tracks[0].YandexID != "" {
				t.Fatalf("regular pair %+v", pl)
			}
		}
	}
	if len(linked) != 2 || len(spotify.deleted)+len(yandex.deleted) != 0 {
		t.Fatalf("linked %+v, deleted %v/%v", linked, spotify.deleted, yandex.deleted)
	}
}

func TestSyncPlaylistPostponesRemovalsWhileEntriesAreUnreadable(t *testing.T) {
	spotify := &syncProvider{tracks: []domain.RemoteTrack{{}}} // an entry Spotify did not return
	yandex := &syncProvider{tracks: []domain.RemoteTrack{{ID: "y1", Title: "Song"}}}
	s := newTestSyncService(t, spotify, yandex)
	pl := testPlaylist()
	pl.Tracks = []domain.Track{{ID: "t1", Title: "Song", SpotifyID: "s1", YandexID: "y1"}}
	storePlaylists(t, s, pl)

	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); err != nil {
		t.Fatal(err)
	}
	if len(yandex.removed) != 0 || len(s.store.View().Playlists[0].Tracks) != 1 {
		t.Fatalf("Yandex removed %v; snapshot %+v", yandex.removed, s.store.View().Playlists[0].Tracks)
	}
}

func TestSyncPlaylistKeepsLookupsWhenAddFails(t *testing.T) {
	limit := &domain.RateLimitError{Platform: domain.Spotify, Until: time.Now().Add(time.Hour)}
	spotify := &syncProvider{
		results: []domain.RemoteTrack{{ID: "s1", Title: "Song", Artists: []string{"A"}}},
		addErr:  limit,
	}
	yandex := &syncProvider{tracks: []domain.RemoteTrack{{ID: "y1", Title: "Song", Artists: []string{"A"}}}}
	s := newTestSyncService(t, spotify, yandex)
	pl := storePlaylists(t, s, testPlaylist())

	pending, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists))
	if !errors.As(err, new(*domain.RateLimitError)) || dropRateLimits(err) != nil {
		t.Fatalf("error = %v; want only the rate limit", err)
	}
	tracks := s.store.View().Playlists[0].Tracks
	// The link is reverted, since the track is not on Spotify yet, and stays pending.
	if pending != 1 || len(tracks) != 1 || tracks[0].SpotifyID != "" || len(tracks[0].NotFound) != 0 {
		t.Fatalf("pending %d; snapshot %+v", pending, tracks)
	}
}

func TestAddTracksRejectsOnlyRefusedTracks(t *testing.T) {
	spotify := &syncProvider{refuse: map[string]bool{"bad": true}}
	s := newTestSyncService(t, spotify, &syncProvider{})

	failed, err := s.addTracks(t.Context(), domain.Spotify, "sp", []string{"good", "bad"})
	if err == nil || len(failed) != 1 || failed["bad"] != addRejected {
		t.Fatalf("failed %v, err %v", failed, err)
	}
	if !slices.Contains(spotify.addedIDs, "good") {
		t.Fatalf("the good track was not added: %v", spotify.addedIDs)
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
	pl := storePlaylists(t, s, testPlaylist())

	pending, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists))
	if err != nil {
		t.Fatal(err)
	}
	first := s.store.View().Playlists[0]
	if got := len(first.Tracks); got != lookupBatch+1 {
		t.Fatalf("first pass saved %d tracks; want %d", got, lookupBatch+1)
	}
	if spotify.searches == 0 || pending != 1 || len(first.Tracks[lookupBatch].NotFound) != 0 {
		t.Fatalf("first pass: %d searches, %d pending; last track = %+v", spotify.searches, pending, first.Tracks[lookupBatch])
	}

	pending, err = s.syncPlaylist(t.Context(), first, newLookupBudget(), newLinkIndex(s.store.View().Playlists))
	if err != nil {
		t.Fatal(err)
	}
	last := s.store.View().Playlists[0].Tracks[lookupBatch]
	if pending != 0 || !slices.Contains(last.NotFound, domain.Spotify) {
		t.Fatalf("second pass: %d pending; last track = %+v", pending, last)
	}
}

func TestSyncPlaylistPostponesLookupsOnRateLimit(t *testing.T) {
	limit := &domain.RateLimitError{Platform: domain.Spotify, Until: time.Now().Add(time.Hour)}
	spotify := &syncProvider{searchErr: limit}
	yandex := &syncProvider{tracks: []domain.RemoteTrack{{ID: "1", Title: "One"}, {ID: "2", Title: "Two"}}}
	s := newTestSyncService(t, spotify, yandex)
	pl := storePlaylists(t, s, testPlaylist())

	pending, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists))
	if err != nil {
		t.Fatalf("rate limit reported as an error: %v", err)
	}
	if spotify.searches != 1 {
		t.Fatalf("made %d searches after the rate limit; want 1", spotify.searches)
	}
	tracks := s.store.View().Playlists[0].Tracks
	if pending != 2 || len(tracks) != 2 || len(tracks[0].NotFound)+len(tracks[1].NotFound) != 0 {
		t.Fatalf("pending %d; tracks %+v", pending, tracks)
	}
}

func TestSyncPlaylistKeepsObservedTracksOnSearchError(t *testing.T) {
	spotify := &syncProvider{searchErr: context.DeadlineExceeded}
	yandex := &syncProvider{tracks: []domain.RemoteTrack{{ID: "1", Title: "Song"}}}
	s := newTestSyncService(t, spotify, yandex)
	pl := storePlaylists(t, s, testPlaylist())

	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); !errors.Is(err, context.DeadlineExceeded) {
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

func testPlaylist() domain.Playlist {
	return domain.Playlist{ID: "local", Name: "Test playlist", SpotifyID: "sp", YandexID: "1001"}
}

func storePlaylists(t *testing.T, s *Service, playlists ...domain.Playlist) domain.Playlist {
	t.Helper()
	if err := s.store.Update(func(st *domain.State) error {
		st.Playlists = playlists
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return playlists[0]
}

func hasPair(playlists []domain.Playlist, spotifyID, yandexID string) bool {
	return slices.ContainsFunc(playlists, func(p domain.Playlist) bool {
		return p.SpotifyID == spotifyID && p.YandexID == yandexID
	})
}

type syncProvider struct {
	domain.Provider
	playlists []domain.RemotePlaylist
	tracks    []domain.RemoteTrack
	created   []string
	deleted   []string
	searches  int
	searchErr error
	results   []domain.RemoteTrack
	addErr    error
	refuse    map[string]bool // ids rejected by AddTracks
	addedIDs  []string
	removed   []string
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

func (p *syncProvider) DeletePlaylist(_ context.Context, id string) error {
	p.deleted = append(p.deleted, id)
	return nil
}

func (p *syncProvider) PlaylistTracks(context.Context, string) ([]domain.RemoteTrack, error) {
	return p.tracks, nil
}

func (p *syncProvider) Search(context.Context, string, int) ([]domain.RemoteTrack, error) {
	p.searches++
	return p.results, p.searchErr
}

func (p *syncProvider) AddTracks(_ context.Context, _ string, ids []string) error {
	if p.addErr != nil {
		return p.addErr
	}
	for _, id := range ids {
		if p.refuse[id] {
			return errors.New("refused: " + id)
		}
	}
	p.addedIDs = append(p.addedIDs, ids...)
	return nil
}

func (p *syncProvider) RemoveTracks(_ context.Context, _ string, ids []string) error {
	p.removed = append(p.removed, ids...)
	return nil
}
