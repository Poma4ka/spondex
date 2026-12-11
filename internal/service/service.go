package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"spondex/internal/domain"
	"spondex/internal/infrastructure/spotify"
	"spondex/internal/infrastructure/yandex"
	"spondex/internal/storage"
)

var (
	ErrBusy     = errors.New("sync is in progress, try again later")
	ErrNotFound = errors.New("not found")
	ErrNotReady = errors.New("both platforms must be authorized")
	ErrInvalid  = errors.New("invalid input")
)

type Service struct {
	store     *storage.Store
	spotify   *spotify.Client
	yandex    *yandex.Client
	providers map[domain.Platform]domain.Provider

	// mu serializes everything that modifies remote playlists.
	mu      sync.Mutex
	syncing atomic.Bool
	trigger chan struct{}

	stateMu    sync.Mutex
	oauthState string
	deviceCode string
}

func New(store *storage.Store, sp *spotify.Client, ya *yandex.Client) *Service {
	s := &Service{
		store:     store,
		spotify:   sp,
		yandex:    ya,
		providers: map[domain.Platform]domain.Provider{domain.Spotify: sp, domain.Yandex: ya},
		trigger:   make(chan struct{}, 1),
	}

	st := store.View()
	if st.SpotifyApp != nil {
		sp.SetApp(*st.SpotifyApp)
	}
	if st.Spotify != nil {
		sp.SetToken(st.Spotify)
	}
	if st.Yandex != nil {
		ya.Restore(st.Yandex)
	}
	return s
}

// Run performs a sync on start, every interval, and whenever TriggerSync is called.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// followUp fires the next batch of a large import; there is at most one pending at a time.
	var followUp <-chan time.Time

	s.TriggerSync()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.trigger:
		case <-followUp:
		}
		followUp = nil
		if !s.ready() {
			continue
		}
		pending, err := s.Sync(ctx)
		if err != nil {
			log.Error().Err(err).Msg("sync failed")
		}
		// The initial import is split into small batches; the next one starts soon unless a
		// platform asked to wait, in which case the regular interval applies.
		if pending > 0 && err == nil && s.spotify.RateLimitedUntil().IsZero() {
			followUp = time.After(followUpDelay)
		}
	}
}

func (s *Service) TriggerSync() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

func (s *Service) ready() bool { return s.spotify.Authorized() && s.yandex.Authorized() }

type SpotifyStatus struct {
	Configured  bool   `json:"configured"`
	Authorized  bool   `json:"authorized"`
	ClientID    string `json:"clientId"`
	RedirectURI string `json:"redirectUri"`
}

type YandexStatus struct {
	Authorized  bool       `json:"authorized"`
	TokenURL    string     `json:"tokenUrl"`
	Expiry      *time.Time `json:"expiry,omitempty"`
	AutoRefresh bool       `json:"autoRefresh"`
}

type Status struct {
	Spotify   SpotifyStatus `json:"spotify"`
	Yandex    YandexStatus  `json:"yandex"`
	Syncing   bool          `json:"syncing"`
	LastSync  time.Time     `json:"lastSync"`
	LastError string        `json:"lastError,omitempty"`
	// SpotifyLimitedUntil is set while Spotify rejects requests; matching resumes after it.
	SpotifyLimitedUntil *time.Time `json:"spotifyLimitedUntil,omitempty"`
}

func (s *Service) Status() Status {
	st := s.store.View()
	yandexStatus := YandexStatus{Authorized: s.yandex.Authorized(), TokenURL: yandex.TokenURL}
	if tok := s.yandex.Token(); tok != nil && !tok.Expiry.IsZero() {
		yandexStatus.Expiry = &tok.Expiry
		yandexStatus.AutoRefresh = tok.RefreshToken != ""
	}
	var limited *time.Time
	if until := s.spotify.RateLimitedUntil(); !until.IsZero() {
		limited = &until
	}
	return Status{
		SpotifyLimitedUntil: limited,
		Spotify: SpotifyStatus{
			Configured:  s.spotify.Configured(),
			Authorized:  s.spotify.Authorized(),
			ClientID:    s.spotify.ClientID(),
			RedirectURI: s.spotify.RedirectURI(),
		},
		Yandex:    yandexStatus,
		Syncing:   s.syncing.Load(),
		LastSync:  st.LastSync,
		LastError: st.LastError,
	}
}

// SetSpotifyApp validates and stores Spotify app credentials and returns the URL to authorize
// the user. An empty secret keeps the stored one, so re-login does not require re-entering it.
func (s *Service) SetSpotifyApp(ctx context.Context, app domain.SpotifyApp) (string, error) {
	app.ClientID = strings.TrimSpace(app.ClientID)
	app.ClientSecret = strings.TrimSpace(app.ClientSecret)
	if app.ClientSecret == "" {
		if stored := s.store.View().SpotifyApp; stored != nil && stored.ClientID == app.ClientID {
			app.ClientSecret = stored.ClientSecret
		}
	}
	if app.ClientID == "" || app.ClientSecret == "" {
		return "", fmt.Errorf("%w: client id and client secret are required", ErrInvalid)
	}
	if err := s.spotify.ValidateApp(ctx, app); err != nil {
		return "", fmt.Errorf("%w: spotify rejected credentials: %w", ErrInvalid, err)
	}

	if err := s.store.Update(func(st *domain.State) error {
		if st.SpotifyApp == nil || *st.SpotifyApp != app {
			st.Spotify = nil
		}
		st.SpotifyApp = &app
		return nil
	}); err != nil {
		return "", err
	}
	s.spotify.SetApp(app)
	return s.SpotifyAuthURL(), nil
}

func (s *Service) SpotifyAuthURL() string {
	state := newID()
	s.stateMu.Lock()
	s.oauthState = state
	s.stateMu.Unlock()
	return s.spotify.AuthURL(state)
}

func (s *Service) SpotifyCallback(ctx context.Context, state, code string) error {
	s.stateMu.Lock()
	expected := s.oauthState
	s.oauthState = ""
	s.stateMu.Unlock()
	if expected == "" || state != expected {
		return errors.New("invalid oauth state")
	}
	if err := s.spotify.Exchange(ctx, code); err != nil {
		return err
	}
	s.TriggerSync()
	return nil
}

// SetYandexToken stores a manually entered token. Such tokens cannot be refreshed.
func (s *Service) SetYandexToken(ctx context.Context, token string) error {
	return s.saveYandexToken(ctx, &domain.OAuthToken{AccessToken: strings.TrimSpace(token)})
}

// StartYandexDeviceAuth begins the device flow; the user confirms the returned code on ya.ru/device.
func (s *Service) StartYandexDeviceAuth(ctx context.Context) (*yandex.DeviceCode, error) {
	code, err := s.yandex.StartDeviceAuth(ctx)
	if err != nil {
		return nil, err
	}
	s.stateMu.Lock()
	s.deviceCode = code.DeviceCode
	s.stateMu.Unlock()
	return code, nil
}

// PollYandexDeviceAuth reports whether the user has confirmed the device code.
func (s *Service) PollYandexDeviceAuth(ctx context.Context) (bool, error) {
	s.stateMu.Lock()
	code := s.deviceCode
	s.stateMu.Unlock()
	if code == "" {
		return false, fmt.Errorf("%w: device authorization is not started", ErrInvalid)
	}

	tok, err := s.yandex.PollDeviceAuth(ctx, code)
	if errors.Is(err, yandex.ErrAuthorizationPending) {
		return false, nil
	}
	if err != nil {
		s.stateMu.Lock()
		s.deviceCode = ""
		s.stateMu.Unlock()
		return false, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	s.stateMu.Lock()
	s.deviceCode = ""
	s.stateMu.Unlock()
	return true, s.saveYandexToken(ctx, tok)
}

func (s *Service) saveYandexToken(ctx context.Context, tok *domain.OAuthToken) error {
	if err := s.yandex.SetToken(ctx, tok); err != nil {
		return fmt.Errorf("%w: yandex rejected token: %w", ErrInvalid, err)
	}
	if err := s.store.Update(func(st *domain.State) error {
		st.Yandex = tok
		return nil
	}); err != nil {
		return err
	}
	s.TriggerSync()
	return nil
}

func (s *Service) Logout(ctx context.Context, p domain.Platform) error {
	if p == domain.Spotify {
		s.spotify.SetToken(nil)
	} else {
		_ = s.yandex.SetToken(ctx, nil)
	}
	return s.store.Update(func(st *domain.State) error {
		if p == domain.Spotify {
			st.Spotify = nil
		} else {
			st.Yandex = nil
		}
		return nil
	})
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
