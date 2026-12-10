package spotify

import (
	"bytes"
	"context"
	"encoding/json"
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
	apiBase  = "https://api.spotify.com/v1"
	authURL  = "https://accounts.spotify.com/authorize"
	tokenURL = "https://accounts.spotify.com/api/token"
	scopes   = "playlist-read-private playlist-read-collaborative playlist-modify-private playlist-modify-public " +
		"user-library-read user-library-modify"

	pageLimit = 100
	// libraryLimit is the max number of uris per library save/remove request.
	libraryLimit = 40
	maxRetries   = 3
)

type Client struct {
	redirectURI string
	http        *http.Client
	onToken     func(*domain.OAuthToken)

	// refreshMu makes token refresh single-flight without blocking readers of mu.
	refreshMu sync.Mutex

	mu     sync.Mutex
	app    domain.SpotifyApp
	token  *domain.OAuthToken
	userID string
}

// NewClient creates a Spotify client. onToken is called whenever the token changes and must persist it.
func NewClient(redirectURI string, onToken func(*domain.OAuthToken)) *Client {
	return &Client{
		redirectURI: redirectURI,
		http:        &http.Client{Timeout: 30 * time.Second},
		onToken:     onToken,
	}
}

func (c *Client) Platform() domain.Platform { return domain.Spotify }

func (c *Client) RedirectURI() string { return c.redirectURI }

func (c *Client) Configured() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.app.ClientID != "" && c.app.ClientSecret != ""
}

func (c *Client) ClientID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.app.ClientID
}

func (c *Client) Authorized() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token != nil
}

// SetApp replaces the app credentials. Tokens are bound to an app, so they are dropped.
func (c *Client) SetApp(app domain.SpotifyApp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if app != c.app {
		c.token = nil
		c.userID = ""
	}
	c.app = app
}

func (c *Client) SetToken(t *domain.OAuthToken) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = t
	c.userID = ""
}

// ValidateApp checks app credentials with a client credentials grant.
func (c *Client) ValidateApp(ctx context.Context, app domain.SpotifyApp) error {
	_, err := c.requestToken(ctx, app, url.Values{"grant_type": {"client_credentials"}})
	return err
}

func (c *Client) AuthURL(state string) string {
	q := url.Values{
		"client_id":     {c.ClientID()},
		"response_type": {"code"},
		"redirect_uri":  {c.redirectURI},
		"scope":         {scopes},
		"state":         {state},
	}
	return authURL + "?" + q.Encode()
}

// Exchange trades an authorization code for tokens and verifies them with a profile request.
func (c *Client) Exchange(ctx context.Context, code string) error {
	c.mu.Lock()
	app := c.app
	c.mu.Unlock()

	tok, err := c.requestToken(ctx, app, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {c.redirectURI},
	})
	if err != nil {
		return err
	}
	c.mu.Lock()
	prev := c.token
	c.mu.Unlock()
	c.SetToken(tok)
	if _, err := c.currentUserID(ctx); err != nil {
		c.SetToken(prev)
		return fmt.Errorf("spotify token check: %w", err)
	}
	c.onToken(tok)
	return nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (c *Client) requestToken(ctx context.Context, app domain.SpotifyApp, form url.Values) (*domain.OAuthToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(app.ClientID, app.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("spotify token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("spotify token: %s: %s", resp.Status, body)
	}
	var tr tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return nil, fmt.Errorf("spotify token: decode: %w", err)
	}
	return &domain.OAuthToken{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		Expiry:       time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second),
	}, nil
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	if tok, ok := c.validToken(); ok {
		return tok, nil
	}

	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if tok, ok := c.validToken(); ok {
		return tok, nil
	}

	c.mu.Lock()
	cur, app := c.token, c.app
	c.mu.Unlock()
	if cur == nil {
		return "", domain.ErrUnauthorized
	}

	tok, err := c.requestToken(ctx, app, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cur.RefreshToken},
	})
	if err != nil {
		return "", err
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = cur.RefreshToken
	}
	c.mu.Lock()
	c.token = tok
	c.mu.Unlock()
	c.onToken(tok)
	return tok.AccessToken, nil
}

// validToken returns the access token if it is not about to expire.
func (c *Client) validToken() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == nil || time.Until(c.token.Expiry) <= time.Minute {
		return "", false
	}
	return c.token.AccessToken, true
}

// do performs an API request. path may be relative to apiBase or an absolute "next" URL.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	token, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(path, "https://") {
		path = apiBase + path
	}

	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("spotify %s %s: %w", method, path, err)
		}

		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxRetries {
			resp.Body.Close()
			wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			select {
			case <-time.After(time.Duration(wait+1) * time.Second):
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			msg, _ := io.ReadAll(resp.Body)
			return fmt.Errorf("spotify %s %s: %s: %s", method, path, resp.Status, msg)
		}
		if out == nil {
			return nil
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
}

func (c *Client) currentUserID(ctx context.Context) (string, error) {
	c.mu.Lock()
	id := c.userID
	c.mu.Unlock()
	if id != "" {
		return id, nil
	}

	var me struct {
		ID string `json:"id"`
	}
	if err := c.do(ctx, http.MethodGet, "/me", nil, &me); err != nil {
		return "", err
	}
	c.mu.Lock()
	c.userID = me.ID
	c.mu.Unlock()
	return me.ID, nil
}

func (c *Client) Playlists(ctx context.Context) ([]domain.RemotePlaylist, error) {
	me, err := c.currentUserID(ctx)
	if err != nil {
		return nil, err
	}

	next := "/me/playlists?limit=50"
	result := []domain.RemotePlaylist{{ID: domain.LikedID, Name: domain.LikedName}}
	for next != "" {
		var page struct {
			Items []playlist `json:"items"`
			Next  string     `json:"next"`
		}
		if err := c.do(ctx, http.MethodGet, next, nil, &page); err != nil {
			return nil, err
		}
		for _, p := range page.Items {
			// Followed playlists of other users are read-only, so they cannot be synced.
			if p.Owner.ID == me || p.Collaborative {
				result = append(result, domain.RemotePlaylist{ID: p.ID, Name: p.Name})
			}
		}
		next = page.Next
	}
	return result, nil
}

func (c *Client) PlaylistTracks(ctx context.Context, playlistID string) ([]domain.RemoteTrack, error) {
	var result []domain.RemoteTrack
	next := fmt.Sprintf("/playlists/%s/items?limit=%d", url.PathEscape(playlistID), pageLimit)
	if playlistID == domain.LikedID {
		next = "/me/tracks?limit=50"
	}
	for next != "" {
		var page struct {
			Items []playlistItem `json:"items"`
			Next  string         `json:"next"`
		}
		if err := c.do(ctx, http.MethodGet, next, nil, &page); err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			t := it.Item
			if t == nil {
				t = it.Track
			}
			// Local files have no catalog id and cannot be synced.
			if t == nil || t.ID == "" {
				continue
			}
			if t.Type != "track" {
				// Episodes are kept as presence only: they cannot be matched, but must not look removed.
				result = append(result, domain.RemoteTrack{ID: t.ID})
				continue
			}
			result = append(result, t.toDomain())
		}
		next = page.Next
	}
	return result, nil
}

func (c *Client) CreatePlaylist(ctx context.Context, name string) (domain.RemotePlaylist, error) {
	var p playlist
	body := map[string]any{"name": name, "public": false}
	if err := c.do(ctx, http.MethodPost, "/me/playlists", body, &p); err != nil {
		return domain.RemotePlaylist{}, err
	}
	return domain.RemotePlaylist{ID: p.ID, Name: p.Name}, nil
}

// DeletePlaylist removes the playlist from the user's library, which is how Spotify deletes an owned playlist.
func (c *Client) DeletePlaylist(ctx context.Context, playlistID string) error {
	return c.library(ctx, http.MethodDelete, []string{"spotify:playlist:" + playlistID})
}

func (c *Client) AddTracks(ctx context.Context, playlistID string, trackIDs []string) error {
	if playlistID == domain.LikedID {
		return c.library(ctx, http.MethodPut, trackURIs(trackIDs))
	}
	for chunk := range slices.Chunk(trackIDs, pageLimit) {
		uris := make([]string, len(chunk))
		for i, id := range chunk {
			uris[i] = trackURI(id)
		}
		path := fmt.Sprintf("/playlists/%s/items", url.PathEscape(playlistID))
		if err := c.do(ctx, http.MethodPost, path, map[string]any{"uris": uris}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) RemoveTracks(ctx context.Context, playlistID string, trackIDs []string) error {
	if playlistID == domain.LikedID {
		return c.library(ctx, http.MethodDelete, trackURIs(trackIDs))
	}
	for chunk := range slices.Chunk(trackIDs, pageLimit) {
		items := make([]map[string]string, len(chunk))
		for i, id := range chunk {
			items[i] = map[string]string{"uri": trackURI(id)}
		}
		path := fmt.Sprintf("/playlists/%s/items", url.PathEscape(playlistID))
		if err := c.do(ctx, http.MethodDelete, path, map[string]any{"items": items}, nil); err != nil {
			return err
		}
	}
	return nil
}

// library saves (PUT) or removes (DELETE) items in the user's library: Liked Songs tracks or playlists.
func (c *Client) library(ctx context.Context, method string, uris []string) error {
	for chunk := range slices.Chunk(uris, libraryLimit) {
		path := "/me/library?" + url.Values{"uris": {strings.Join(chunk, ",")}}.Encode()
		if err := c.do(ctx, method, path, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) Search(ctx context.Context, query string, limit int) ([]domain.RemoteTrack, error) {
	q := url.Values{"q": {query}, "type": {"track"}, "limit": {strconv.Itoa(limit)}}
	var resp struct {
		Tracks struct {
			Items []track `json:"items"`
		} `json:"tracks"`
	}
	if err := c.do(ctx, http.MethodGet, "/search?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	result := make([]domain.RemoteTrack, 0, len(resp.Tracks.Items))
	for _, t := range resp.Tracks.Items {
		result = append(result, t.toDomain())
	}
	return result, nil
}

func trackURI(id string) string { return "spotify:track:" + id }

func trackURIs(ids []string) []string {
	uris := make([]string, len(ids))
	for i, id := range ids {
		uris[i] = trackURI(id)
	}
	return uris
}
