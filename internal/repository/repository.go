package repository

import "spondex/internal/domain"

type SyncRepository interface {
	Load() ([]domain.Track, error)
	Save(tracks []domain.Track) error
}
