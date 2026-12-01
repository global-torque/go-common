package configurator

import (
	"os"

	"github.com/joho/godotenv"
	"github.com/kelseyhightower/envconfig"
)

// Configuration  is a struct for storing configuration
type Configuration struct {
	Name   string
	Config any
}

// NewConfiguration sets conf from env
func NewConfiguration(conf any, prefixes ...string) error {
	prefix := ""

	err := LoadDotEnv()
	if err != nil {
		return err
	}

	if len(prefixes) > 0 {
		prefix = prefixes[0]
	}

	err = envconfig.Process(prefix, conf)
	if err != nil {
		_ = envconfig.Usage(prefix, conf)

		return err
	}

	err = validateRequiredStrings(conf)
	if err != nil {
		return err
	}

	return nil
}

func LoadDotEnv() error {
	envPath := os.Getenv("ENV_FILE")

	var err error

	if envPath == "" {
		// if .env exists
		_, statErr := os.Stat(".env")
		if statErr == nil {
			err = godotenv.Load(".env")
		}
	} else {
		err = godotenv.Load(envPath) // if path to env file defined, check error
	}

	if err != nil {
		return err
	}

	return nil
}

//nolint:ireturn // The generic API returns the caller-selected configuration type.
func Parse[T any](prefixes ...string) (T, error) {
	var t T
	return t, NewConfiguration(&t, prefixes...)
}
