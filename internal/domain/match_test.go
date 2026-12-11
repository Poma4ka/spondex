package domain

import (
	"testing"
	"time"
)

func TestMatches(t *testing.T) {
	tests := []struct {
		name string
		a, b RemoteTrack
		want bool
	}{
		{
			name: "transliterated title and artist",
			a:    RemoteTrack{Title: "Ленинград-Amsterdam", Artists: []string{"Splean"}},
			b:    RemoteTrack{Title: "Ленинград-амстердам", Artists: []string{"Сплин"}},
			want: true,
		},
		{
			name: "hyphenated title with spaces and transliterated artist",
			a:    RemoteTrack{Title: "Чита - дрита", Artists: []string{"Верка Сердючка"}},
			b:    RemoteTrack{Title: "Чита-дрита", Artists: []string{"Verka Serduchka"}},
			want: true,
		},
		{
			name: "same title, artist spelled in two scripts",
			a:    RemoteTrack{Title: "Чёрная луна", Artists: []string{"Агата Кристи"}},
			b:    RemoteTrack{Title: "Чёрная луна", Artists: []string{"Agatha Christie"}},
			want: true,
		},
		{
			name: "cyrillic title matches latin spelling with the same duration",
			a:    RemoteTrack{Title: "Клубника со льдом", Artists: []string{"Крематорий"}, DurationMs: 189_000},
			b:    RemoteTrack{Title: "Клубника со льдом", Artists: []string{"Krematorij"}, DurationMs: 189_000},
			want: true,
		},
		{
			name: "truncated title with equal duration",
			a:    RemoteTrack{Title: "Плачет девушка...", Artists: []string{"Evgeniy Osin"}, DurationMs: 164_000},
			b:    RemoteTrack{Title: "Плачет девушка в автомате", Artists: []string{"Евгений Осин"}, DurationMs: 164_000},
			want: true,
		},
		{
			name: "numbers differ",
			a:    RemoteTrack{Title: "Track 10", Artists: []string{"Artist"}},
			b:    RemoteTrack{Title: "Track 11", Artists: []string{"Artist"}},
			want: false,
		},
		{
			name: "same song, live version is much longer",
			a:    RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 180_000},
			b:    RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 240_000},
			want: false,
		},
		{
			name: "short title by different artists with different durations",
			a:    RemoteTrack{Title: "Orbit", Artists: []string{"Alpha"}, DurationMs: 200_000},
			b:    RemoteTrack{Title: "Orbit", Artists: []string{"Beta"}, DurationMs: 300_000},
			want: false,
		},
		{
			name: "short title by different artists with equal duration",
			a:    RemoteTrack{Title: "Orbit", Artists: []string{"Alpha"}, DurationMs: 200_000},
			b:    RemoteTrack{Title: "Orbit", Artists: []string{"Beta"}, DurationMs: 200_000},
			want: false,
		},
		{
			name: "different titles by the same artist",
			a:    RemoteTrack{Title: "Road", Artists: []string{"Artist"}},
			b:    RemoteTrack{Title: "River", Artists: []string{"Artist"}},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a.Matches(tt.b); got != tt.want {
				t.Errorf("Matches(%+v, %+v) = %v; want %v", tt.a, tt.b, got, tt.want)
			}
			if got := tt.b.Matches(tt.a); got != tt.want {
				t.Errorf("reverse Matches = %v; want %v", got, tt.want)
			}
		})
	}
}

func TestSameRecording(t *testing.T) {
	base := RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}
	tests := []struct {
		name  string
		other RemoteTrack
		want  bool
	}{
		{"same duration", RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 200_000}, true},
		{"within 3 seconds", RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 203_000}, true},
		{"4 seconds apart is another release", RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 204_000}, false},
		{"version 10 seconds apart matches but is not the same recording", RemoteTrack{Title: "Song", Artists: []string{"Artist"}, DurationMs: 210_000}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := base.SameRecording(tt.other); got != tt.want {
				t.Errorf("SameRecording = %v; want %v", got, tt.want)
			}
		})
	}
}

func TestNormalizeTitle(t *testing.T) {
	tests := map[string]string{
		"Чита - дрита":           "чита - дрита",
		"Song - Remastered 2011": "song",
		"Song (Live)":            "song",
		"Song [Remastered]":      "song",
		"Song - Live Version":    "song",
		"Song feat. Guest":       "song",
		"Чёрная   луна":          "черная луна",
		"Ленинград-Amsterdam":    "ленинград-amsterdam",
		"  Padded  ":             "padded",
	}
	for in, want := range tests {
		if got := NormalizeTitle(in); got != want {
			t.Errorf("NormalizeTitle(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestMatchesIgnoresDurationWhenUnknown(t *testing.T) {
	a := RemoteTrack{Title: "Clubnika so lyodom", Artists: []string{"Krematorij"}}
	b := RemoteTrack{Title: "Clubnika so lyodom", Artists: []string{"Krematorij"}, DurationMs: 900_000}
	if !a.Matches(b) {
		t.Error("unknown duration must not block a match on title and artist")
	}
}

func TestDurationDeltaTolerance(t *testing.T) {
	a := RemoteTrack{DurationMs: 200_000}
	b := RemoteTrack{DurationMs: 214_999}
	if delta, known := a.durationDelta(b); !known || delta != 14999*time.Millisecond {
		t.Errorf("durationDelta = %v, %v", delta, known)
	}
}

func TestIDKey(t *testing.T) {
	tests := []struct {
		p    Platform
		id   string
		want string
	}{
		{Yandex, "12345:678", "12345"},
		{Yandex, "12345", "12345"},
		{Spotify, "abc:def", "abc:def"},
	}
	for _, tt := range tests {
		if got := IDKey(tt.p, tt.id); got != tt.want {
			t.Errorf("IDKey(%s, %q) = %q; want %q", tt.p, tt.id, got, tt.want)
		}
	}
}

func TestSearchQuery(t *testing.T) {
	t1 := RemoteTrack{Title: "Song (Live)", Artists: []string{"Artist", "Guest"}}
	if got := t1.SearchQuery(); got != "Artist song" {
		t.Errorf("SearchQuery = %q", got)
	}
	if got := (RemoteTrack{Title: "Solo"}).SearchQuery(); got != "solo" {
		t.Errorf("SearchQuery without artists = %q", got)
	}
}

func TestCoverByAnotherArtistDoesNotMatch(t *testing.T) {
	original := RemoteTrack{Title: "Плачет девушка в автомате", Artists: []string{"Евгений Осин"}, DurationMs: 164_000}
	cover := RemoteTrack{Title: "Плачет девушка в автомате", Artists: []string{"Гидропаника"}, DurationMs: 164_000}
	if original.Matches(cover) || cover.Matches(original) {
		t.Error("a cover with the same title and length matched the original")
	}
}
