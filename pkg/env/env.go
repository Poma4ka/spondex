package env

import (
	"context"
	"os"

	"github.com/caarlos0/env/v11"
	"github.com/go-playground/validator/v10"
	"github.com/joho/godotenv"
)

var (
	DefaultOptions   = env.Options{}
	DefaultValidator = validator.New()
)

// Read - parse env variables to existing struct and validate it
func Read(config interface{}, dotenvFiles ...string) error {
	err := loadDotenv(dotenvFiles)
	if err != nil {
		return err
	}

	err = env.ParseWithOptions(config, DefaultOptions)
	if err != nil {
		return err
	}

	err = DefaultValidator.StructCtx(context.Background(), config)
	if err != nil {
		return err
	}

	return nil
}

// ReadAs - parse env variables to new struct, validate and return it
func ReadAs[C any](dotenvFiles ...string) (*C, error) {
	var cfg C

	return &cfg, Read(&cfg, dotenvFiles...)
}

func loadDotenv(files []string) error {
	var finalFiles []string

	for _, file := range files {
		_, err := os.Stat(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}

		finalFiles = append(finalFiles, file)
	}

	if len(finalFiles) == 0 {
		return nil
	}

	return godotenv.Overload(finalFiles...)
}
