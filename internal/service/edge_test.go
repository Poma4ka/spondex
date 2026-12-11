package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"spondex/internal/domain"
)

// searchFake answers Search with fixed results or an error; other methods are not used.
type searchFake struct {
	domain.Provider
	authorized bool
	results    []domain.RemoteTrack
	err        error
}

func (p *searchFake) Authorized() bool { return p.authorized }

func (p *searchFake) Search(context.Context, string, int) ([]domain.RemoteTrack, error) {
	return p.results, p.err
}

// limitedSearch makes Search fail with err while other calls go to the embedded fake.
type limitedSearch struct {
	*linkProvider
	err error
}

func (p *limitedSearch) Search(context.Context, string, int) ([]domain.RemoteTrack, error) {
	p.searches++
	return nil, p.err
}

// flakyAdd fails the first fails calls of AddTracks without writing anything; a successful
// write also shows up in the playlist listing, as on a real platform.
type flakyAdd struct {
	*linkProvider
	fails int
}

func (p *flakyAdd) AddTracks(ctx context.Context, id string, ids []string) error {
	if p.fails > 0 {
		p.fails--
		return errors.New("write failed")
	}
	if err := p.linkProvider.AddTracks(ctx, id, ids); err != nil {
		return err
	}
	for _, tid := range ids {
		p.tracks[id] = append(p.tracks[id], song(tid, 200_000))
	}
	return nil
}

// failingDelete fails DeletePlaylist with err.
type failingDelete struct {
	*syncProvider
	err error
}

func (p *failingDelete) DeletePlaylist(context.Context, string) error { return p.err }

func song(id string, durationMs int) domain.RemoteTrack {
	return domain.RemoteTrack{ID: id, Title: "Song", Artists: []string{"Artist"}, DurationMs: durationMs}
}

func TestAddTrackReusesLinkFromAnotherPlaylist(t *testing.T) {
	spotify := &linkProvider{results: []domain.RemoteTrack{song("s-other", 200_000)}}
	yandex := &linkProvider{}
	linked := domain.Track{ID: "t1", Title: "Song", Artists: []string{"Artist"}, SpotifyID: "s1", YandexID: "y1"}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya", Tracks: []domain.Track{linked}},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})

	added, err := s.AddTrack(t.Context(), "b", domain.Track{Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000, YandexID: "y1"})
	if err != nil {
		t.Fatal(err)
	}
	if spotify.searches != 0 {
		t.Fatalf("made %d Spotify searches; want 0 for a song linked elsewhere", spotify.searches)
	}
	if added.SpotifyID != "s1" {
		t.Fatalf("added track Spotify id = %q; want s1", added.SpotifyID)
	}
	if !slices.Equal(spotify.added["sb"], []string{"s1"}) || len(yandex.added["yb"]) != 1 {
		t.Fatalf("Spotify added %v, Yandex added %v", spotify.added, yandex.added)
	}
}

func TestAddTrackReusesNotFoundFromAnotherPlaylist(t *testing.T) {
	spotify := &linkProvider{results: []domain.RemoteTrack{song("s-other", 200_000)}}
	yandex := &linkProvider{}
	missing := domain.Track{ID: "t1", Title: "Song", Artists: []string{"Artist"}, YandexID: "y9", NotFound: []domain.Platform{domain.Spotify}}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya", Tracks: []domain.Track{missing}},
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})

	added, err := s.AddTrack(t.Context(), "b", domain.Track{Title: "Song", Artists: []string{"Artist"}, YandexID: "y9"})
	if err != nil {
		t.Fatal(err)
	}
	if spotify.searches != 0 {
		t.Fatalf("made %d Spotify searches; want 0 for a known not-found song", spotify.searches)
	}
	if !slices.Contains(added.NotFound, domain.Spotify) || len(spotify.added) != 0 {
		t.Fatalf("track %+v, Spotify added %v; want NotFound on Spotify and no write", added, spotify.added)
	}
}

func TestAddTrackWhileOtherPlatformRateLimited(t *testing.T) {
	spotify := &linkProvider{}
	yandex := &linkProvider{}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "b", Name: "B", SpotifyID: "sb", YandexID: "yb"})
	s.providers[domain.Spotify] = &limitedSearch{linkProvider: spotify, err: &domain.RateLimitError{Platform: domain.Spotify, Until: time.Now().Add(time.Hour)}}

	added, err := s.AddTrack(t.Context(), "b", domain.Track{Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000, YandexID: "y5"})
	if err != nil {
		t.Fatalf("AddTrack failed on a rate limit: %v", err)
	}
	if len(added.NotFound) != 0 {
		t.Fatalf("track marked not found %v during a rate limit", added.NotFound)
	}
	if len(spotify.added) != 0 || !slices.Equal(yandex.added["yb"], []string{"y5"}) {
		t.Fatalf("Spotify added %v, Yandex added %v", spotify.added, yandex.added)
	}
	b, _ := s.Playlist("b")
	if len(b.Tracks) != 1 || len(b.Tracks[0].NotFound) != 0 {
		t.Fatalf("stored tracks %+v", b.Tracks)
	}
}

func TestDeleteLikedPlaylistIsRejected(t *testing.T) {
	spotify := &syncProvider{}
	yandex := &syncProvider{}
	s := newTestSyncService(t, spotify, yandex)
	storePlaylists(t, s, domain.Playlist{ID: "liked", Name: domain.LikedName, SpotifyID: domain.LikedID, YandexID: "1001"})

	if err := s.DeletePlaylist(t.Context(), "liked"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("error = %v; want ErrInvalid", err)
	}
	if len(spotify.deleted)+len(yandex.deleted) != 0 {
		t.Fatalf("liked playlist deleted: Spotify %v, Yandex %v", spotify.deleted, yandex.deleted)
	}
}

func TestDeletePlaylistPartialFailureFinishesOnNextSync(t *testing.T) {
	common := domain.RemotePlaylist{ID: domain.LikedID, Name: domain.LikedName}
	spotify := &syncProvider{playlists: []domain.RemotePlaylist{common, {ID: "sp-road", Name: "Road"}}}
	yandex := &syncProvider{playlists: []domain.RemotePlaylist{common, {ID: "1001", Name: "Road"}}}
	s := newTestSyncService(t, spotify, yandex)
	storePlaylists(t, s,
		domain.Playlist{ID: "liked", Name: domain.LikedName, SpotifyID: domain.LikedID, YandexID: domain.LikedID},
		domain.Playlist{ID: "road", Name: "Road", SpotifyID: "sp-road", YandexID: "1001"})
	s.providers[domain.Yandex] = &failingDelete{syncProvider: yandex, err: errors.New("yandex down")}

	if err := s.DeletePlaylist(t.Context(), "road"); err == nil {
		t.Fatal("DeletePlaylist succeeded although Yandex failed")
	}
	if !slices.Equal(spotify.deleted, []string{"sp-road"}) {
		t.Fatalf("Spotify deleted %v; want [sp-road]", spotify.deleted)
	}
	road, err := s.Playlist("road")
	if err != nil {
		t.Fatal(err)
	}
	if road.SpotifyID != "" || road.YandexID != "1001" {
		t.Fatalf("after partial delete: Spotify %q, Yandex %q; want Spotify cleared and Yandex kept", road.SpotifyID, road.YandexID)
	}

	s.providers[domain.Yandex] = yandex
	if _, err := s.linkPlaylists(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(yandex.deleted, []string{"1001"}) || len(spotify.created) != 0 {
		t.Fatalf("next sync: Yandex deleted %v, Spotify created %v; want the deletion finished", yandex.deleted, spotify.created)
	}
}

func TestSearchReturnsOtherPlatformWhenOneIsRateLimited(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	s := newTestSyncService(t, nil, nil)
	s.providers = map[domain.Platform]domain.Provider{
		domain.Spotify: &searchFake{authorized: true, err: &domain.RateLimitError{Platform: domain.Spotify, Until: until}},
		domain.Yandex:  &searchFake{authorized: true, results: []domain.RemoteTrack{song("y1", 200_000)}},
	}

	res, err := s.Search(t.Context(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tracks) != 1 || res.Tracks[0].YandexID != "y1" || res.Tracks[0].SpotifyID != "" {
		t.Fatalf("tracks = %+v; want the Yandex result only", res.Tracks)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Platform != domain.Spotify ||
		res.Warnings[0].LimitedUntil == nil || !res.Warnings[0].LimitedUntil.Equal(until) {
		t.Fatalf("warnings = %+v; want a Spotify warning limited until %v", res.Warnings, until)
	}
}

func TestSearchReportsGenericFailureAsWarning(t *testing.T) {
	s := newTestSyncService(t, nil, nil)
	s.providers = map[domain.Platform]domain.Provider{
		domain.Spotify: &searchFake{authorized: true, results: []domain.RemoteTrack{song("s1", 200_000)}},
		domain.Yandex:  &searchFake{authorized: true, err: errors.New("timeout")},
	}

	res, err := s.Search(t.Context(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tracks) != 1 || res.Tracks[0].SpotifyID != "s1" {
		t.Fatalf("tracks = %+v; want the Spotify result", res.Tracks)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Platform != domain.Yandex || res.Warnings[0].Error == "" || res.Warnings[0].LimitedUntil != nil {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
}

func TestSearchFailsWhenEveryPlatformFails(t *testing.T) {
	s := newTestSyncService(t, nil, nil)
	s.providers = map[domain.Platform]domain.Provider{
		domain.Spotify: &searchFake{authorized: true, err: errors.New("down")},
		domain.Yandex:  &searchFake{authorized: true, err: errors.New("down")},
	}
	if _, err := s.Search(t.Context(), "song"); err == nil {
		t.Fatal("search succeeded with no results from any platform")
	}
}

func TestSearchMergesSameRecordingAcrossPlatforms(t *testing.T) {
	s := newTestSyncService(t, nil, nil)
	s.providers = map[domain.Platform]domain.Provider{
		domain.Spotify: &searchFake{authorized: true, results: []domain.RemoteTrack{song("s1", 200_000)}},
		domain.Yandex:  &searchFake{authorized: true, results: []domain.RemoteTrack{song("y1", 201_000)}},
	}
	res, err := s.Search(t.Context(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tracks) != 1 || res.Tracks[0].SpotifyID != "s1" || res.Tracks[0].YandexID != "y1" {
		t.Fatalf("tracks = %+v; want one merged track", res.Tracks)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings %+v", res.Warnings)
	}
}

func TestServiceLockRejectsConcurrentMutation(t *testing.T) {
	s := newTestSyncService(t, &syncProvider{}, &syncProvider{})
	if err := s.lock(); err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if err := s.lock(); !errors.Is(err, ErrBusy) {
		t.Fatalf("second lock = %v; want ErrBusy", err)
	}
	if _, err := s.AddTrack(t.Context(), "local", domain.Track{Title: "x"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("AddTrack while locked = %v; want ErrBusy", err)
	}
	s.mu.Unlock()
	if err := s.lock(); err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	s.mu.Unlock()
}

func TestRemovedOnOnePlatformIsRemovedOnOtherAndNotReAdded(t *testing.T) {
	spotify := &linkProvider{tracks: map[string][]domain.RemoteTrack{"sa": nil}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{"ya": {song("y1", 200_000)}}}
	track := domain.Track{ID: "t1", Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000, SpotifyID: "s1", YandexID: "y1"}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya", Tracks: []domain.Track{track}})
	pl, _ := s.Playlist("a")

	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); err != nil {
		t.Fatal(err)
	}
	if pl, _ = s.Playlist("a"); len(pl.Tracks) != 0 {
		t.Fatalf("stored tracks %+v; want none", pl.Tracks)
	}
	// The platform no longer lists the removed track, so the next pass must stay quiet.
	yandex.tracks["ya"] = nil
	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); err != nil {
		t.Fatal(err)
	}
	if pl, _ = s.Playlist("a"); len(pl.Tracks) != 0 {
		t.Fatalf("next pass stored tracks %+v; want none", pl.Tracks)
	}
	if !slices.Equal(yandex.removed["ya"], []string{"y1"}) {
		t.Fatalf("Yandex removed %v; want [y1]", yandex.removed)
	}
	if len(spotify.added)+len(yandex.added) != 0 || spotify.searches != 0 {
		t.Fatalf("re-added %v/%v with %d searches", spotify.added, yandex.added, spotify.searches)
	}
}

func TestFirstRunMergesSameSongFromBothPlatforms(t *testing.T) {
	spotify := &linkProvider{tracks: map[string][]domain.RemoteTrack{"sa": {song("s1", 200_000)}}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{"ya": {song("y1", 200_000)}}}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya"})
	pl, _ := s.Playlist("a")

	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Playlist("a")
	if len(got.Tracks) != 1 || got.Tracks[0].SpotifyID != "s1" || got.Tracks[0].YandexID != "y1" {
		t.Fatalf("stored tracks %+v; want one track linked on both platforms", got.Tracks)
	}
	if len(spotify.added)+len(yandex.added) != 0 || spotify.searches+yandex.searches != 0 {
		t.Fatalf("writes %v/%v, searches %d/%d; want none", spotify.added, yandex.added, spotify.searches, yandex.searches)
	}
}

func TestInterruptedWriteIsIdempotentOnNextPass(t *testing.T) {
	spotify := &linkProvider{tracks: map[string][]domain.RemoteTrack{"sa": {song("s1", 200_000)}}}
	yandex := &linkProvider{tracks: map[string][]domain.RemoteTrack{"ya": nil}, results: []domain.RemoteTrack{song("y1", 200_000)}}
	s := newLinkTestService(t, spotify, yandex,
		domain.Playlist{ID: "a", Name: "A", SpotifyID: "sa", YandexID: "ya"})
	flaky := &flakyAdd{linkProvider: yandex, fails: 1}
	s.providers[domain.Yandex] = flaky

	pl, _ := s.Playlist("a")
	if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); err == nil {
		t.Fatal("first pass succeeded although the Yandex write failed")
	}
	if len(yandex.added["ya"]) != 0 {
		t.Fatalf("Yandex got writes %v before failing", yandex.added)
	}

	for pass := range 2 {
		pl, _ = s.Playlist("a")
		if _, err := s.syncPlaylist(t.Context(), pl, newLookupBudget(), newLinkIndex(s.store.View().Playlists)); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
	}
	if !slices.Equal(yandex.added["ya"], []string{"y1"}) {
		t.Fatalf("Yandex additions %v; want exactly [y1]", yandex.added)
	}
	if len(spotify.removed["sa"]) != 0 {
		t.Fatalf("Spotify removals %v after an interrupted sync; want none", spotify.removed)
	}
	got, _ := s.Playlist("a")
	if len(got.Tracks) != 1 || got.Tracks[0].SpotifyID != "s1" || got.Tracks[0].YandexID != "y1" {
		t.Fatalf("stored tracks %+v", got.Tracks)
	}
}

func TestMergeHalvesJoinsSeveralPairs(t *testing.T) {
	tracks := []domain.Track{
		{ID: "a", Title: "Ленинград-Amsterdam", Artists: []string{"Splean"}, DurationMs: 164_000, SpotifyID: "s1", NotFound: []domain.Platform{domain.Yandex}},
		{ID: "b", Title: "Ленинград-амстердам", Artists: []string{"Сплин"}, DurationMs: 164_000, YandexID: "y1"},
		{ID: "c", Title: "Song Two", Artists: []string{"Other"}, DurationMs: 100_000, SpotifyID: "s2"},
		{ID: "d", Title: "Song Three", Artists: []string{"Third"}, DurationMs: 300_000, YandexID: "y3"},
		{ID: "e", Title: "Song Four", Artists: []string{"Fourth"}, DurationMs: 90_000, SpotifyID: "s4"},
		{ID: "f", Title: "Song Five", Artists: []string{"Fifth"}, DurationMs: 100_000, SpotifyID: "s5"},
		{ID: "g", Title: "Song Five", Artists: []string{"Fifth"}, DurationMs: 200_000, YandexID: "y5"},
		{ID: "h", Title: "Linked", Artists: []string{"X"}, SpotifyID: "s9", YandexID: "y9"},
		{ID: "i", Title: "Чита - дрита", Artists: []string{"Верка Сердючка"}, DurationMs: 200_000, SpotifyID: "sh"},
		{ID: "j", Title: "Чита-дрита", Artists: []string{"Verka Serduchka"}, DurationMs: 200_000, YandexID: "yi"},
	}

	got := mergeHalves(tracks)
	if len(got) != 8 {
		t.Fatalf("got %d tracks; want 8 (two pairs merged)", len(got))
	}
	pairs := 0
	for _, tr := range got {
		if tr.SpotifyID != "" && tr.YandexID != "" {
			pairs++
		}
		if tr.SpotifyID == "s1" && (tr.YandexID != "y1" || tr.NotFound != nil) {
			t.Errorf("merged track %+v; want Yandex y1 and no not-found marker", tr)
		}
		if tr.SpotifyID == "s5" && tr.YandexID != "" {
			t.Errorf("tracks with different durations were merged: %+v", tr)
		}
	}
	// Existing linked track plus the two merged pairs.
	if pairs != 3 {
		t.Fatalf("%d linked tracks; want 3", pairs)
	}
}
