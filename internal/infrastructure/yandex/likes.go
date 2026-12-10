package yandex

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"spondex/internal/domain"
)

// Liked tracks ("Мне нравится") are not a regular playlist in the API and have their own endpoints.

func (c *Client) likedTracks(ctx context.Context) ([]domain.RemoteTrack, error) {
	uid, err := c.userID(ctx)
	if err != nil {
		return nil, err
	}
	var resp response[struct {
		Library struct {
			Tracks []struct {
				ID flexID `json:"id"`
			} `json:"tracks"`
		} `json:"library"`
	}]
	if err := c.do(ctx, http.MethodGet, "/users/"+uid+"/likes/tracks", nil, &resp); err != nil {
		return nil, err
	}

	liked := resp.Result.Library.Tracks
	ids := make([]string, len(liked))
	for i, t := range liked {
		ids[i] = string(t.ID)
	}
	fetched, err := c.tracks(ctx, ids)
	if err != nil {
		return nil, err
	}

	result := make([]domain.RemoteTrack, 0, len(ids))
	for _, id := range ids {
		t, ok := fetched[id]
		if !ok {
			// Keep presence without details so sync does not mistake it for a removal.
			result = append(result, domain.RemoteTrack{ID: id})
			continue
		}
		result = append(result, t.toDomain())
	}
	return result, nil
}

// changeLikes calls likes/tracks/add-multiple or likes/tracks/remove.
func (c *Client) changeLikes(ctx context.Context, action string, trackIDs []string) error {
	uid, err := c.userID(ctx)
	if err != nil {
		return err
	}
	form := url.Values{"track-ids": {strings.Join(trackIDs, ",")}}
	return c.do(ctx, http.MethodPost, "/users/"+uid+"/likes/tracks/"+action, form, nil)
}
