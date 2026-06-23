package spotify

import (
	"encoding/json"
	"fmt"
	"net/http"
	"spondex/internal/domain"
)

type Client struct {
	accessToken string
}

func NewClient(accessToken string) *Client {
	return &Client{accessToken: accessToken}
}

func (c *Client) GetLikedTracks() ([]domain.Track, error) {
	req, err := http.NewRequest("GET", "https://api.spotify.com/v1/me/tracks?limit=50", nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+c.accessToken)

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
	for _, item := range tracksResp.Items {
		artistName := "Unknown"
		if len(item.Track.Artists) > 0 {
			artistName = item.Track.Artists[0].Name
		}
		tracks = append(tracks, domain.Track{
			ID:     item.Track.ID,
			Title:  item.Track.Name,
			Artist: artistName,
		})
	}

	return tracks, nil
}

func (c *Client) AddTrack(track domain.Track) error    { return nil } // Implement if needed
func (c *Client) RemoveTrack(track domain.Track) error { return nil } // Implement if needed
