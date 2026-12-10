package yandex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"spondex/internal/domain"
)

const (
	apiBase = "https://api.music.yandex.net"

	tracksBatch = 200
)

var errWrongRevision = errors.New("yandex: wrong playlist revision")

type Client struct {
	http    *http.Client
	onToken func(*domain.OAuthToken)

	// refreshMu makes token refresh single-flight without blocking readers of mu.
	refreshMu sync.Mutex

	mu    sync.Mutex
	token *domain.OAuthToken
	uid   string
}

// NewClient creates a Yandex Music client. onToken is called after a token refresh and must persist it.
func NewClient(onToken func(*domain.OAuthToken)) *Client {
	return &Client{http: &http.Client{Timeout: 30 * time.Second}, onToken: onToken}
}

func (c *Client) Platform() domain.Platform { return domain.Yandex }

func (c *Client) Authorized() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token != nil
}

// Token returns the current token, used to show its expiry in the UI.
func (c *Client) Token() *domain.OAuthToken {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == nil {
		return nil
	}
	t := *c.token
	return &t
}

// Restore loads a stored token without network calls; it is refreshed and verified on first use.
func (c *Client) Restore(t *domain.OAuthToken) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token, c.uid = t, ""
}

// SetToken validates a new token with an account status request. A nil token logs out.
func (c *Client) SetToken(ctx context.Context, t *domain.OAuthToken) error {
	if t == nil {
		c.Restore(nil)
		return nil
	}
	uid, err := c.accountUID(ctx, t.AccessToken)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.token, c.uid = t, uid
	c.mu.Unlock()
	return nil
}

func (c *Client) accountUID(ctx context.Context, accessToken string) (string, error) {
	var status response[struct {
		Account struct {
			UID *int64 `json:"uid"`
		} `json:"account"`
	}]
	if err := c.doWithToken(ctx, accessToken, http.MethodGet, "/account/status", nil, &status); err != nil {
		return "", err
	}
	if status.Result.Account.UID == nil {
		return "", errors.New("yandex: token is invalid or expired")
	}
	return strconv.FormatInt(*status.Result.Account.UID, 10), nil
}

func (c *Client) userID(ctx context.Context) (string, error) {
	c.mu.Lock()
	uid := c.uid
	c.mu.Unlock()
	if uid != "" {
		return uid, nil
	}

	token, err := c.accessToken(ctx)
	if err != nil {
		return "", err
	}
	if uid, err = c.accountUID(ctx, token); err != nil {
		return "", err
	}
	c.mu.Lock()
	c.uid = uid
	c.mu.Unlock()
	return uid, nil
}

func (c *Client) do(ctx context.Context, method, path string, form url.Values, out any) error {
	token, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	return c.doWithToken(ctx, token, method, path, form, out)
}

func (c *Client) doWithToken(ctx context.Context, token, method, path string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBase+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "OAuth "+token)
	req.Header.Set("X-Yandex-Music-Client", "YandexMusicAndroid/24023621")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("yandex %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusPreconditionFailed {
		return errWrongRevision
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("yandex %s %s: %s: %s", method, path, resp.Status, msg)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Playlists(ctx context.Context) ([]domain.RemotePlaylist, error) {
	uid, err := c.userID(ctx)
	if err != nil {
		return nil, err
	}
	var resp response[[]playlist]
	if err := c.do(ctx, http.MethodGet, "/users/"+uid+"/playlists/list", nil, &resp); err != nil {
		return nil, err
	}
	result := make([]domain.RemotePlaylist, 0, len(resp.Result)+1)
	result = append(result, domain.RemotePlaylist{ID: domain.LikedID, Name: domain.LikedName})
	for _, p := range resp.Result {
		result = append(result, domain.RemotePlaylist{ID: string(p.Kind), Name: p.Title})
	}
	return result, nil
}

func (c *Client) playlist(ctx context.Context, kind string) (*playlist, error) {
	uid, err := c.userID(ctx)
	if err != nil {
		return nil, err
	}
	var resp response[playlist]
	if err := c.do(ctx, http.MethodGet, "/users/"+uid+"/playlists/"+kind, nil, &resp); err != nil {
		return nil, err
	}
	return &resp.Result, nil
}

func (c *Client) PlaylistTracks(ctx context.Context, playlistID string) ([]domain.RemoteTrack, error) {
	if playlistID == domain.LikedID {
		return c.likedTracks(ctx)
	}
	p, err := c.playlist(ctx, playlistID)
	if err != nil {
		return nil, err
	}

	// Playlists may come without track details; those are fetched separately.
	var missing []string
	for _, it := range p.Tracks {
		if it.Track == nil {
			missing = append(missing, string(it.ID))
		}
	}
	fetched, err := c.tracks(ctx, missing)
	if err != nil {
		return nil, err
	}

	result := make([]domain.RemoteTrack, 0, len(p.Tracks))
	for _, it := range p.Tracks {
		t := it.Track
		if t == nil {
			ft, ok := fetched[string(it.ID)]
			if !ok {
				// Keep presence without details so sync does not mistake it for a removal.
				result = append(result, domain.RemoteTrack{ID: string(it.ID)})
				continue
			}
			t = &ft
		}
		result = append(result, t.toDomain())
	}
	return result, nil
}

func (c *Client) tracks(ctx context.Context, ids []string) (map[string]track, error) {
	result := make(map[string]track, len(ids))
	for batch := range slices.Chunk(ids, tracksBatch) {
		var resp response[[]track]
		form := url.Values{"track-ids": {strings.Join(batch, ",")}}
		if err := c.do(ctx, http.MethodPost, "/tracks/", form, &resp); err != nil {
			return nil, err
		}
		for _, t := range resp.Result {
			result[string(t.ID)] = t
		}
	}
	return result, nil
}

func (c *Client) CreatePlaylist(ctx context.Context, name string) (domain.RemotePlaylist, error) {
	uid, err := c.userID(ctx)
	if err != nil {
		return domain.RemotePlaylist{}, err
	}
	var resp response[playlist]
	form := url.Values{"title": {name}, "visibility": {"private"}}
	if err := c.do(ctx, http.MethodPost, "/users/"+uid+"/playlists/create", form, &resp); err != nil {
		return domain.RemotePlaylist{}, err
	}
	return domain.RemotePlaylist{ID: string(resp.Result.Kind), Name: resp.Result.Title}, nil
}

func (c *Client) DeletePlaylist(ctx context.Context, playlistID string) error {
	uid, err := c.userID(ctx)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/users/"+uid+"/playlists/"+playlistID+"/delete", nil, nil)
}

func (c *Client) change(ctx context.Context, kind string, revision int, ops ...diffOp) (int, error) {
	uid, err := c.userID(ctx)
	if err != nil {
		return 0, err
	}
	var resp response[playlist]
	form := url.Values{"diff": {encodeDiff(ops...)}, "revision": {strconv.Itoa(revision)}}
	if err := c.do(ctx, http.MethodPost, "/users/"+uid+"/playlists/"+kind+"/change-relative", form, &resp); err != nil {
		return 0, err
	}
	return resp.Result.Revision, nil
}

// withRevision runs fn against a fresh playlist, retrying once if the playlist changed concurrently.
func (c *Client) withRevision(ctx context.Context, kind string, fn func(p *playlist) error) error {
	for attempt := 0; ; attempt++ {
		p, err := c.playlist(ctx, kind)
		if err != nil {
			return err
		}
		err = fn(p)
		if errors.Is(err, errWrongRevision) && attempt == 0 {
			continue
		}
		return err
	}
}

func (c *Client) AddTracks(ctx context.Context, playlistID string, trackIDs []string) error {
	if playlistID == domain.LikedID {
		return c.changeLikes(ctx, "add-multiple", trackIDs)
	}
	tracks := make([]diffTrack, len(trackIDs))
	for i, id := range trackIDs {
		tracks[i] = toDiffTrack(id)
	}
	return c.withRevision(ctx, playlistID, func(p *playlist) error {
		at := len(p.Tracks)
		_, err := c.change(ctx, playlistID, p.Revision, diffOp{Op: "insert", At: &at, Tracks: tracks})
		return err
	})
}

func (c *Client) RemoveTracks(ctx context.Context, playlistID string, trackIDs []string) error {
	if playlistID == domain.LikedID {
		return c.changeLikes(ctx, "remove", trackIDs)
	}
	// Keyed by track id; values are full "trackId:albumId" ids for the delete diff.
	remove := make(map[string]string, len(trackIDs))
	for _, id := range trackIDs {
		remove[domain.IDKey(domain.Yandex, id)] = id
	}

	return c.withRevision(ctx, playlistID, func(p *playlist) error {
		revision := p.Revision
		// Delete from the end so earlier positions stay valid.
		for i := len(p.Tracks) - 1; i >= 0; i-- {
			it := p.Tracks[i]
			full, ok := remove[string(it.ID)]
			if !ok {
				continue
			}
			if it.Track != nil {
				full = it.Track.fullID()
			}
			from, to := i, i+1
			var err error
			revision, err = c.change(ctx, playlistID, revision,
				diffOp{Op: "delete", From: &from, To: &to, Tracks: []diffTrack{toDiffTrack(full)}})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (c *Client) Search(ctx context.Context, query string, limit int) ([]domain.RemoteTrack, error) {
	q := url.Values{"text": {query}, "type": {"track"}, "page": {"0"}, "nocorrect": {"false"}}
	var resp response[struct {
		Tracks struct {
			Results []track `json:"results"`
		} `json:"tracks"`
	}]
	if err := c.do(ctx, http.MethodGet, "/search?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	results := resp.Result.Tracks.Results
	if len(results) > limit {
		results = results[:limit]
	}
	out := make([]domain.RemoteTrack, len(results))
	for i, t := range results {
		out[i] = t.toDomain()
	}
	return out, nil
}
