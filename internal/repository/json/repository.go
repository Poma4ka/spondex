package repository

import (
	"encoding/json"
	"os"
	"sync"

	"spondex/internal/domain"
)

// SyncRepository handles persistent storage of synced tracks state.
type SyncRepository interface {
	Load() ([]domain.Track, error)
	Save(tracks []domain.Track) error
}

type jsonRepository struct {
	filePath string
	mu       sync.RWMutex
}

func NewJSONRepository(filePath string) SyncRepository {
	return &jsonRepository{filePath: filePath}
}

func (r *jsonRepository) Load() ([]domain.Track, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	data, err := os.ReadFile(r.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return []domain.Track{}, nil
		}
		return nil, err
	}

	var tracks []domain.Track
	err = json.Unmarshal(data, &tracks)
	return tracks, err
}

func (r *jsonRepository) Save(tracks []domain.Track) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	data, err := json.MarshalIndent(tracks, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(r.filePath, data, 0644)
}
