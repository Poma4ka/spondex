package spotify

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spondex/internal/domain"
)

// fakeTransport answers requests from a script and counts them; no network is used.
type fakeTransport struct {
	requests atomic.Int32
	respond  func(req *http.Request) *http.Response
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.requests.Add(1)
	return f.respond(req), nil
}

func response(status int, body string, headers ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

func newFakeClient(t *testing.T, respond func(*http.Request) *http.Response) (*Client, *fakeTransport) {
	t.Helper()
	ft := &fakeTransport{respond: respond}
	c := NewClient("http://localhost/callback", func(*domain.OAuthToken) {})
	c.http = &http.Client{Transport: ft}
	c.SetToken(&domain.OAuthToken{AccessToken: "token", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)})
	return c, ft
}

func TestLongRetryAfterFailsFastAndBlocksEndpointGroup(t *testing.T) {
	c, ft := newFakeClient(t, func(*http.Request) *http.Response {
		return response(http.StatusTooManyRequests, "", "Retry-After", "600")
	})

	start := time.Now()
	_, err := c.Search(t.Context(), "song", 10)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("429 with long Retry-After took %v; want an immediate failure", elapsed)
	}
	var limited *domain.RateLimitError
	if !errors.As(err, &limited) {
		t.Fatalf("error = %v; want *domain.RateLimitError", err)
	}
	if !limited.Until.After(time.Now().Add(9 * time.Minute)) {
		t.Fatalf("Until = %v; want about 10 minutes ahead", limited.Until)
	}
	if got := c.RateLimitedUntil(); !got.Equal(limited.Until) {
		t.Fatalf("RateLimitedUntil = %v; want %v", got, limited.Until)
	}

	_, err = c.Search(t.Context(), "another", 10)
	if !errors.As(err, &limited) {
		t.Fatalf("second call error = %v; want *domain.RateLimitError", err)
	}
	if n := ft.requests.Load(); n != 1 {
		t.Fatalf("made %d HTTP requests; want 1 (second call must not reach the network)", n)
	}
}

func TestRateLimitDoesNotBlockOtherEndpointGroups(t *testing.T) {
	c, ft := newFakeClient(t, func(req *http.Request) *http.Response {
		if strings.Contains(req.URL.Path, "/search") {
			return response(http.StatusTooManyRequests, "", "Retry-After", "600")
		}
		return response(http.StatusOK, `{"id":"user"}`)
	})

	if _, err := c.Search(t.Context(), "song", 10); err == nil {
		t.Fatal("search succeeded despite 429")
	}
	var out map[string]any
	if err := c.do(t.Context(), http.MethodGet, "/me/playlists", nil, &out); err != nil {
		t.Fatalf("/me/playlists blocked by a /search rate limit: %v", err)
	}
	if n := ft.requests.Load(); n != 2 {
		t.Fatalf("made %d HTTP requests; want 2", n)
	}
}

func TestShortRetryAfterIsRetried(t *testing.T) {
	var calls atomic.Int32
	c, ft := newFakeClient(t, func(*http.Request) *http.Response {
		if calls.Add(1) == 1 {
			return response(http.StatusTooManyRequests, "", "Retry-After", "0")
		}
		return response(http.StatusOK, `{"tracks":{"items":[{"id":"s1","name":"Song","artists":[{"name":"Artist"}],"duration_ms":200000}]}}`)
	})

	start := time.Now()
	tracks, err := c.Search(t.Context(), "song", 10)
	if err != nil {
		t.Fatalf("search after a short 429: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("retry took %v; want under 3s", elapsed)
	}
	if n := ft.requests.Load(); n != 2 {
		t.Fatalf("made %d HTTP requests; want 2", n)
	}
	if len(tracks) != 1 || tracks[0].ID != "s1" {
		t.Fatalf("tracks = %+v", tracks)
	}
	if !c.RateLimitedUntil().IsZero() {
		t.Fatalf("RateLimitedUntil = %v after a successful retry; want zero", c.RateLimitedUntil())
	}
}

func TestServerErrorIsNotRateLimit(t *testing.T) {
	c, _ := newFakeClient(t, func(*http.Request) *http.Response {
		return response(http.StatusInternalServerError, "boom")
	})
	_, err := c.Search(t.Context(), "song", 10)
	var limited *domain.RateLimitError
	if err == nil || errors.As(err, &limited) {
		t.Fatalf("error = %v; want a plain failure", err)
	}
	if !c.RateLimitedUntil().IsZero() {
		t.Fatal("a 500 response set a rate limit")
	}
}

func TestEndpointGroup(t *testing.T) {
	tests := map[string]string{
		"https://api.spotify.com/v1/search?q=x":           "search",
		"/search?q=x&type=track":                          "search",
		"https://api.spotify.com/v1/playlists/abc/tracks": "playlists",
		"/me/playlists":                                   "me/playlists",
		"https://api.spotify.com/v1/me/tracks?offset=50":  "me/tracks",
		"/me/library?uris=spotify:track:1":                "me/library",
		"/me":                                             "me",
	}
	for in, want := range tests {
		if got := endpointGroup(in); got != want {
			t.Errorf("endpointGroup(%q) = %q; want %q", in, got, want)
		}
	}
}
