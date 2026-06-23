package spotify

import (
	"encoding/json"
	"fmt"
	"net/http"

	"spondex/internal/domain"
)

type Client struct {
	accessToken string
	client      *http.Client
}

func NewClient(accessToken string) *Client {
	return &Client{accessToken: accessToken, client: &http.Client{}}
}

func (c *Client) doRequest(method, url string) (*http.Response, error) {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	return c.client.Do(req)
}

func (c *Client) GetLikedTracks() ([]domain.Track, error) {
	var tracks []domain.Track
	url := "https://api.spotify.com/v1/me/tracks?limit=50"

	for url != "" {
		resp, err := c.doRequest("GET", url)
		if err != nil {
			return nil, err
		}

		var fullResp struct {
			Items []TrackItem `json:"items"`
			Next  string      `json:"next"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&fullResp); err != nil {
			resp.Body.Close()
			return nil, err
		}
		resp.Body.Close()

		for _, item := range fullResp.Items {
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
		url = fullResp.Next
	}

	return tracks, nil
}

func (c *Client) AddTrack(track domain.Track) error {
	url := fmt.Sprintf("https://api.spotify.com/v1/me/tracks?ids=%s", track.ID)
	resp, err := c.doRequest("PUT", url)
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
	url := fmt.Sprintf("https://api.spotify.com/v1/me/tracks?ids=%s", track.ID)
	resp, err := c.doRequest("DELETE", url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code on remove: %d", resp.StatusCode)
	}
	return nil
}
