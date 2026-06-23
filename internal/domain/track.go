package domain

// Track represents a music track in a generic format.
type Track struct {
	ID     string
	Title  string
	Artist string
}

// Provider defines the interface for interacting with music platforms.
type Provider interface {
	GetLikedTracks() ([]Track, error)
	AddTrack(track Track) error
	RemoveTrack(track Track) error
}
