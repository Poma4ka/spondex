package service

import (
	"slices"

	"spondex/internal/domain"
)

// linkIndex is what is known about tracks of one platform on the other one, collected from all
// playlists. A song present in several playlists is searched for only once.
type linkIndex map[domain.Platform]map[string]linkInfo

type linkInfo struct {
	id       string // counterpart id on the other platform
	notFound bool
}

func newLinkIndex(playlists []domain.Playlist) linkIndex {
	links := linkIndex{domain.Spotify: {}, domain.Yandex: {}}
	for _, pl := range playlists {
		for _, t := range pl.Tracks {
			for _, p := range platforms {
				o := domain.Other(p)
				id := t.PlatformID(p)
				switch {
				case id == "":
				case t.PlatformID(o) != "":
					links.remember(p, id, linkInfo{id: t.PlatformID(o)})
				case slices.Contains(t.NotFound, o) && !hasDuplicate(pl.Tracks, t, p):
					links.remember(p, id, linkInfo{notFound: true})
				}
			}
		}
	}
	return links
}

// remember stores what is known about track id of platform p. A found counterpart is never
// replaced by a failed lookup.
func (l linkIndex) remember(p domain.Platform, id string, info linkInfo) {
	key := domain.IDKey(p, id)
	if old, ok := l[p][key]; ok && !old.notFound && info.notFound {
		return
	}
	l[p][key] = info
}

// rememberLink stores a found pair in both directions.
func (l linkIndex) rememberLink(p domain.Platform, id string, o domain.Platform, counterpart string) {
	l.remember(p, id, linkInfo{id: counterpart})
	l.remember(o, counterpart, linkInfo{id: id})
}

func (l linkIndex) lookup(p domain.Platform, id string) (linkInfo, bool) {
	info, ok := l[p][domain.IDKey(p, id)]
	return info, ok
}

// hasDuplicate reports whether tracks hold another release of the same song on platform p.
// A lookup of such a track may fail only because its counterpart is taken by the other release,
// so its failure says nothing about the song in other playlists.
func hasDuplicate(tracks []domain.Track, t domain.Track, p domain.Platform) bool {
	return slices.ContainsFunc(tracks, func(u domain.Track) bool {
		return u.ID != t.ID && u.PlatformID(p) != "" && u.Remote(p).Matches(t.Remote(p))
	})
}

// reuseLinks links tracks to counterparts already known from any playlist, without searching.
// Counterparts missing from the playlist are queued in toAdd; counterparts being removed from the
// playlist in this pass are skipped, a regular lookup handles such tracks.
func reuseLinks(kept, removed []domain.Track, links linkIndex, active map[domain.Platform]bool,
	present, known map[domain.Platform]map[string]bool, toAdd map[domain.Platform][]string,
) []domain.Track {
	for i := 0; i < len(kept); i++ {
		for _, o := range platforms {
			p := domain.Other(o)
			t := &kept[i]
			if !active[o] || t.PlatformID(o) != "" || t.PlatformID(p) == "" || slices.Contains(t.NotFound, o) {
				continue
			}
			info, ok := links.lookup(p, t.PlatformID(p))
			if !ok {
				continue
			}
			if info.notFound {
				t.MarkNotFound(o)
				continue
			}

			key := domain.IDKey(o, info.id)
			holds := func(x domain.Track) bool {
				return x.PlatformID(o) != "" && domain.IDKey(o, x.PlatformID(o)) == key
			}
			if slices.ContainsFunc(removed, holds) {
				continue
			}
			j := slices.IndexFunc(kept, holds)
			switch {
			case j < 0:
				t.SetPlatformID(o, info.id)
				known[o][key] = true
				if !present[o][key] {
					toAdd[o] = append(toAdd[o], info.id)
				}
			case kept[j].PlatformID(p) == "":
				// The counterpart is in this playlist as an unlinked half: join the two entries.
				t.SetPlatformID(o, kept[j].PlatformID(o))
				kept = slices.Delete(kept, j, j+1)
				if j < i {
					i--
				}
			}
			// Otherwise the counterpart is linked to another release here; a regular lookup follows.
		}
	}
	return kept
}
