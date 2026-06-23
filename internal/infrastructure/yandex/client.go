package yandex

import (
	"encoding/json"
	"fmt"
	"net/http"
	"spondex/internal/domain"
)

type Client struct {
	token  string
	userID string
}

func NewClient(token, userID string) *Client {
	return &Client{token: token, userID: userID}
}

func (c *Client) GetLikedTracks() ([]domain.Track, error) {
	req, err := http.NewRequest("GET", "https://api.music.yandex.ru/landing-blocks/collection/playlist-with-likes?count=1000", nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "OAuth "+c.token)
	req.Header.Set("X-Yandex-Music-Multi-Auth-User-Id", c.userID)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36")

	resp, err := http.DefaultClient.Do(req)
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

func (c *Client) AddTrack(track domain.Track) error    { return nil } // Implement if needed
func (c *Client) RemoveTrack(track domain.Track) error { return nil } // Implement if needed
