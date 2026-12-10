package yandex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"spondex/internal/domain"
)

const (
	oauthBase = "https://oauth.yandex.ru"
	// Public credentials of the official Yandex Music app; the API accepts only its tokens.
	clientID     = "23cabbbdc6cd418abb4b39c32c41195d"
	clientSecret = "53bc75238f0c4d08a118e51fe9203300"

	// TokenURL issues a token via the implicit flow, for entering a token manually.
	TokenURL = oauthBase + "/authorize?response_type=token&client_id=" + clientID

	// Tokens live about a year; refresh well before expiry.
	refreshBefore = 7 * 24 * time.Hour
)

var ErrAuthorizationPending = errors.New("yandex: authorization pending")

// DeviceCode is what the user needs to confirm access on another device.
type DeviceCode struct {
	DeviceCode      string `json:"-"`
	UserCode        string `json:"userCode"`
	VerificationURL string `json:"verificationUrl"`
	ExpiresIn       int    `json:"expiresIn"`
	Interval        int    `json:"interval"`
}

// StartDeviceAuth starts the device flow: the user enters UserCode at VerificationURL.
func (c *Client) StartDeviceAuth(ctx context.Context) (*DeviceCode, error) {
	var resp struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURL string `json:"verification_url"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if err := c.oauthRequest(ctx, "/device/code", url.Values{"client_id": {clientID}}, &resp); err != nil {
		return nil, err
	}
	return &DeviceCode{
		DeviceCode:      resp.DeviceCode,
		UserCode:        resp.UserCode,
		VerificationURL: resp.VerificationURL,
		ExpiresIn:       resp.ExpiresIn,
		Interval:        resp.Interval,
	}, nil
}

// PollDeviceAuth returns ErrAuthorizationPending until the user confirms the code.
func (c *Client) PollDeviceAuth(ctx context.Context, deviceCode string) (*domain.OAuthToken, error) {
	return c.requestToken(ctx, url.Values{"grant_type": {"device_code"}, "code": {deviceCode}})
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	t := c.token
	c.mu.Unlock()
	if t == nil {
		return "", domain.ErrUnauthorized
	}
	if !needsRefresh(t) {
		return t.AccessToken, nil
	}

	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	c.mu.Lock()
	t = c.token
	c.mu.Unlock()
	if t == nil {
		return "", domain.ErrUnauthorized
	}
	if !needsRefresh(t) {
		return t.AccessToken, nil
	}

	fresh, err := c.requestToken(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.RefreshToken}})
	if err != nil {
		// The old token is still usable until it expires; refresh is retried on the next request.
		if time.Now().Before(t.Expiry) {
			return t.AccessToken, nil
		}
		return "", err
	}
	if fresh.RefreshToken == "" {
		fresh.RefreshToken = t.RefreshToken
	}
	c.mu.Lock()
	c.token = fresh
	c.mu.Unlock()
	c.onToken(fresh)
	return fresh.AccessToken, nil
}

func needsRefresh(t *domain.OAuthToken) bool {
	return t.RefreshToken != "" && !t.Expiry.IsZero() && time.Until(t.Expiry) < refreshBefore
}

func (c *Client) requestToken(ctx context.Context, form url.Values) (*domain.OAuthToken, error) {
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)

	var resp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := c.oauthRequest(ctx, "/token", form, &resp); err != nil {
		return nil, err
	}
	return &domain.OAuthToken{
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		Expiry:       time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second),
	}, nil
}

func (c *Client) oauthRequest(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, oauthBase+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("yandex oauth: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "authorization_pending" || e.Error == "slow_down" {
			return ErrAuthorizationPending
		}
		return fmt.Errorf("yandex oauth: %s: %s %s", resp.Status, e.Error, e.Description)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
