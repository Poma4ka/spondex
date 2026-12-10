package domain

import (
	"strings"
	"time"
)

const (
	// minSimilarity tolerates small spelling differences after transliteration.
	minSimilarity = 0.85
	// sameRecordingDelta is the max duration difference for two entries to be the same recording.
	sameRecordingDelta = 3 * time.Second
	// maxVersionDelta separates versions of a song: beyond it a track is a live, remix or edit version.
	maxVersionDelta = 15 * time.Second
	// minLooseTitle is the min title key length for which a title alone identifies a recording.
	minLooseTitle = 10
	// minSkeleton is the min consonant skeleton length to compare artists by it.
	minSkeleton = 3
)

var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh",
	'з': "z", 'и': "i", 'й': "i", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o",
	'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f", 'х': "kh", 'ц': "ts",
	'ч': "ch", 'ш': "sh", 'щ': "shch", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu",
	'я': "ya", 'і': "i", 'ї': "i", 'є': "e", 'ґ': "g",
}

// Spelling variants that different romanization schemes produce for the same sound.
var phonetic = strings.NewReplacer(
	"shch", "s", "sch", "s", "tch", "c", "kh", "h", "zh", "z", "sh", "s", "ch", "c",
	"ts", "c", "tz", "c", "ph", "f", "ck", "k", "x", "ks", "q", "k", "w", "v", "j", "i", "y", "i",
)

// looseKey reduces a string to a script-independent form, so that "Крематорий" and
// "Krematorij" produce the same key.
func looseKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if l, ok := translit[r]; ok {
			b.WriteString(l)
		} else if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	key := phonetic.Replace(b.String())

	// Collapse doubled letters ("ii" -> "i", "ll" -> "l"); digits are kept as is.
	out := make([]byte, 0, len(key))
	for i := 0; i < len(key); i++ {
		if i == 0 || key[i] != key[i-1] || (key[i] >= '0' && key[i] <= '9') {
			out = append(out, key[i])
		}
	}
	return string(out)
}

func similar(a, b string) bool {
	ka, kb := looseKey(a), looseKey(b)
	// Numbers are never fuzzy: "Track 10" and "Track 11" are different songs.
	if digitsOf(ka) != digitsOf(kb) {
		return false
	}
	if ka == kb {
		return ka != ""
	}
	longest := max(len(ka), len(kb))
	if longest < 5 {
		return false
	}
	return 1-float64(levenshtein(ka, kb))/float64(longest) >= minSimilarity
}

// Matches reports whether two tracks are the same song: similar title, a similar artist and
// a duration that does not point to another version.
func (t RemoteTrack) Matches(o RemoteTrack) bool {
	delta, known := t.durationDelta(o)
	if delta > maxVersionDelta {
		return false
	}
	title := NormalizeTitle(t.Title)
	if !similarTitle(title, NormalizeTitle(o.Title)) {
		return false
	}
	for _, a := range t.Artists {
		for _, b := range o.Artists {
			if similarArtist(a, b) {
				return true
			}
		}
	}
	// Artists romanized irregularly ("Сплин" / "Splean"): a long title with the same duration is enough.
	return known && delta <= sameRecordingDelta && len(looseKey(title)) >= minLooseTitle
}

// SameRecording is Matches plus a close duration, used to collapse duplicate releases.
func (t RemoteTrack) SameRecording(o RemoteTrack) bool {
	delta, _ := t.durationDelta(o)
	return t.Matches(o) && delta <= sameRecordingDelta
}

// durationDelta is the duration difference; known is false when a duration is missing.
func (t RemoteTrack) durationDelta(o RemoteTrack) (delta time.Duration, known bool) {
	if t.DurationMs == 0 || o.DurationMs == 0 {
		return 0, false
	}
	d := time.Duration(t.DurationMs-o.DurationMs) * time.Millisecond
	if d < 0 {
		d = -d
	}
	return d, true
}

func digitsOf(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// Transliterate writes Cyrillic letters in Latin, keeping everything else as is.
func Transliterate(s string) string {
	var b strings.Builder
	for _, r := range s {
		lower := []rune(strings.ToLower(string(r)))[0]
		if l, ok := translit[lower]; ok {
			b.WriteString(l)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

var skeletonPhonetic = strings.NewReplacer("th", "t", "c", "k")

// skeleton keeps only consonants of the loose key. Established Latin spellings of artist names
// ("Splean" / "Сплин", "Agatha Christie" / "Агата Кристи") differ mostly in vowels.
func skeleton(s string) string {
	key := skeletonPhonetic.Replace(looseKey(s))
	out := make([]byte, 0, len(key))
	for i := 0; i < len(key); i++ {
		ch := key[i]
		if strings.IndexByte("aeiou", ch) >= 0 || (len(out) > 0 && out[len(out)-1] == ch) {
			continue
		}
		out = append(out, ch)
	}
	return string(out)
}

// similarArtist allows spelling differences that transliteration cannot predict.
func similarArtist(a, b string) bool {
	if similar(a, b) {
		return true
	}
	sa := skeleton(a)
	return len(sa) >= minSkeleton && sa == skeleton(b)
}

// minEllipsisPrefix is the min loose key length of a truncated title to compare it as a prefix.
const minEllipsisPrefix = 8

// similarTitle also accepts titles truncated by a platform: "Плачет девушка..." matches
// "Плачет девушка в автомате".
func similarTitle(a, b string) bool {
	if similar(a, b) {
		return true
	}
	return truncatedPrefixOf(a, b) || truncatedPrefixOf(b, a)
}

func truncatedPrefixOf(short, full string) bool {
	trimmed := strings.TrimRight(short, " ")
	if !strings.HasSuffix(trimmed, "...") && !strings.HasSuffix(trimmed, "…") {
		return false
	}
	prefix := looseKey(trimmed)
	return len(prefix) >= minEllipsisPrefix && strings.HasPrefix(looseKey(full), prefix)
}
