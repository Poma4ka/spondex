package tracks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"spondex/internal/domain"
	"spondex/internal/repository"
)

// ensure implementation
var _ repository.TracksRepository = (*jsonRepository)(nil)

type jsonRepository struct {
	filePath string
	mu       sync.RWMutex
}

func NewJSONRepository(dbPath string) repository.TracksRepository {
	return &jsonRepository{filePath: filepath.Join(dbPath, filename)}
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
