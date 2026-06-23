package yandex

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"spondex/internal/domain"
)

type Client struct {
	token  string
	userID string
	client *http.Client
}

func NewClient(token string) (*Client, error) {
	c := &Client{token: token, client: &http.Client{}}

	var err error

	c.userID, err = c.GetUserID()
	if err != nil {
		return nil, err
	}

	return c, nil
}

func (c *Client) doRequest(method, path string, body io.Reader) (*http.Response, error) {
	u := "https://api.music.yandex.ru" + "/" + strings.TrimPrefix(path, "/")

	req, err := http.NewRequest(method, u, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "OAuth "+c.token)
	req.Header.Set("X-Yandex-Music-Multi-Auth-User-Id", c.userID)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36")
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	return c.client.Do(req)
}

func (c *Client) GetLikedTracks() ([]domain.Track, error) {
	path := fmt.Sprintf("/users/%s/likes/tracks", c.userID)
	resp, err := c.doRequest("GET", path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	var tracksResp TracksResponse
	if err := json.NewDecoder(resp.Body).Decode(&tracksResp); err != nil {
		return nil, err
	}

	var tracks []domain.Track
	for _, t := range tracksResp.Tracks {
		artistName := "Unknown"
		if len(t.Artists) > 0 {
			artistName = t.Artists[0].Name
		}
		tracks = append(tracks, domain.Track{
			ID:     t.ID,
			Title:  t.Title,
			Artist: artistName,
		})
	}

	return tracks, nil
}

func (c *Client) GetUserID() (string, error) {
	resp, err := c.doRequest("GET", "/account/status", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected status code on account status: %d", resp.StatusCode)
	}

	var statusResp struct {
		Result struct {
			Account struct {
				UID int64 `json:"uid"`
			} `json:"account"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d", statusResp.Result.Account.UID), nil
}

func (c *Client) AddTrack(track domain.Track) error {
	path := fmt.Sprintf("/users/%s/likes/tracks/add-multiple", c.userID)
	data := url.Values{}
	data.Set("track-ids", track.ID)

	resp, err := c.doRequest("POST", path, strings.NewReader(data.Encode()))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code on add: %d", resp.StatusCode)
	}
	return nil
}

func (c *Client) RemoveTrack(track domain.Track) error {
	path := fmt.Sprintf("/users/%s/likes/tracks/remove", c.userID)
	data := url.Values{}
	data.Set("track-ids", track.ID)

	resp, err := c.doRequest("POST", path, strings.NewReader(data.Encode()))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code on remove: %d", resp.StatusCode)
	}
	return nil
}
