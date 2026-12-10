package spotify

import "spondex/internal/domain"

type artist struct {
	Name string `json:"name"`
}

type track struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	Name       string   `json:"name"`
	DurationMs int      `json:"duration_ms"`
	Artists    []artist `json:"artists"`
}

func (t track) toDomain() domain.RemoteTrack {
	artists := make([]string, len(t.Artists))
	for i, a := range t.Artists {
		artists[i] = a.Name
	}
	return domain.RemoteTrack{ID: t.ID, Title: t.Name, Artists: artists, DurationMs: t.DurationMs}
}

// playlistItem carries the track under "item" (current API) or "track" (legacy field name).
type playlistItem struct {
	Item  *track `json:"item"`
	Track *track `json:"track"`
}

type playlist struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Collaborative bool   `json:"collaborative"`
	Owner         struct {
		ID string `json:"id"`
	} `json:"owner"`
}
