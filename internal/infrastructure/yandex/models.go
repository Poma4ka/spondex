package yandex

import (
	"bytes"
	"encoding/json"
	"strings"

	"spondex/internal/domain"
)

type response[T any] struct {
	Result T `json:"result"`
}

// flexID accepts ids encoded either as JSON strings or numbers.
type flexID string

func (f *flexID) UnmarshalJSON(b []byte) error {
	*f = flexID(strings.Trim(string(bytes.TrimSpace(b)), `"`))
	return nil
}

type artist struct {
	Name string `json:"name"`
}

type album struct {
	ID flexID `json:"id"`
}

type track struct {
	ID         flexID   `json:"id"`
	Title      string   `json:"title"`
	Version    string   `json:"version"`
	DurationMs int      `json:"durationMs"`
	Artists    []artist `json:"artists"`
	Albums     []album  `json:"albums"`
}

// fullID returns "trackId:albumId", the form required by playlist modifications.
func (t track) fullID() string {
	if len(t.Albums) == 0 {
		return string(t.ID)
	}
	return string(t.ID) + ":" + string(t.Albums[0].ID)
}

func (t track) toDomain() domain.RemoteTrack {
	artists := make([]string, len(t.Artists))
	for i, a := range t.Artists {
		artists[i] = a.Name
	}
	title := t.Title
	if t.Version != "" {
		title += " (" + t.Version + ")"
	}
	return domain.RemoteTrack{ID: t.fullID(), Title: title, Artists: artists, DurationMs: t.DurationMs}
}

type trackItem struct {
	ID    flexID `json:"id"`
	Track *track `json:"track"`
}

type playlist struct {
	Kind     flexID      `json:"kind"`
	Title    string      `json:"title"`
	Revision int         `json:"revision"`
	Tracks   []trackItem `json:"tracks"`
}

type diffTrack struct {
	ID      string `json:"id"`
	AlbumID string `json:"albumId"`
}

type diffOp struct {
	Op     string      `json:"op"`
	At     *int        `json:"at,omitempty"`
	From   *int        `json:"from,omitempty"`
	To     *int        `json:"to,omitempty"`
	Tracks []diffTrack `json:"tracks"`
}

func toDiffTrack(fullID string) diffTrack {
	id, albumID, _ := strings.Cut(fullID, ":")
	return diffTrack{ID: id, AlbumID: albumID}
}

func encodeDiff(ops ...diffOp) string {
	data, _ := json.Marshal(ops)
	return string(data)
}
