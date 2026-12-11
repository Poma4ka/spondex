package domain

import (
	"regexp"
	"strings"
)

type Platform string

const (
	Spotify Platform = "spotify"
	Yandex  Platform = "yandex"
)

// RemoteTrack is a track as seen on a single platform. In a playlist listing, an entry without
// an ID is one the platform could not return (e.g. a track gone from the catalog), and an entry
// without a title is known only by its ID.
type RemoteTrack struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artists    []string `json:"artists"`
	DurationMs int      `json:"durationMs"`
}

// RemotePlaylist is a playlist as seen on a single platform.
type RemotePlaylist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var (
	bracketsRe = regexp.MustCompile(`\s*[(\[][^)\]]*[)\]]`)
	// suffixRe strips " - Remastered 2011"-like decorations, but not titles such as "Чита - дрита".
	suffixRe = regexp.MustCompile(`(?i)\s+-\s+.*\b(remaster(ed)?|live|version|edit|mix|mono|stereo|radio|acoustic|demo|instrumental|bonus|single|edition|original)\b.*$`)
	featRe   = regexp.MustCompile(`\s+(feat\.?|ft\.?|featuring)\s+.*$`)
	spaceRe  = regexp.MustCompile(`\s+`)
)

// NormalizeTitle strips decorations like "(Remastered 2011)", " - Live Version" or "feat. X".
func NormalizeTitle(s string) string {
	s = strings.ToLower(s)
	s = bracketsRe.ReplaceAllString(s, "")
	s = suffixRe.ReplaceAllString(s, "")
	s = featRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "ё", "е")
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

// SearchQuery builds a free-text query used to find the track on another platform.
func (t RemoteTrack) SearchQuery() string {
	artist := ""
	if len(t.Artists) > 0 {
		artist = t.Artists[0]
	}
	return strings.TrimSpace(artist + " " + NormalizeTitle(t.Title))
}

// IDKey returns the comparable part of a platform track id.
// Yandex ids look like "trackId:albumId" and the album part may vary between listings.
func IDKey(p Platform, id string) string {
	if p == Yandex {
		id, _, _ = strings.Cut(id, ":")
	}
	return id
}
