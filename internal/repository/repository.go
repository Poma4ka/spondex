package repository

import "spondex/internal/domain"

type TracksRepository interface {
	Load() ([]domain.Track, error)
	Save(tracks []domain.Track) error
}
