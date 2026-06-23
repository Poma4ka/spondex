package musicclient

import "spondex/internal/domain"

type MockProvider struct{}

func (p *MockProvider) GetLikedTracks() ([]domain.Track, error) {
	return []domain.Track{{ID: "1", Title: "Test", Artist: "Artist"}}, nil
}
func (p *MockProvider) AddTrack(track domain.Track) error    { return nil }
func (p *MockProvider) RemoveTrack(track domain.Track) error { return nil }
