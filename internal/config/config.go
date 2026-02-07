package config

import (
	"fmt"
	"os"
	"strings"

	toml "github.com/pelletier/go-toml"
)

// Config holds the top-level application configuration.
type Config struct {
	S3          S3Config          `toml:"s3"`
	Credentials CredentialsConfig `toml:"credentials"`
}

// S3Config holds S3 connection and backup settings.
type S3Config struct {
	Endpoint   string `toml:"endpoint"`
	Bucket     string `toml:"bucket"`
	Region     string `toml:"region"`
	BackupName string `toml:"backup_name"`
}

// CredentialsConfig holds authentication credentials.
type CredentialsConfig struct {
	AccessKey string `toml:"access_key"`
	SecretKey string `toml:"secret_key"`
}

// Load reads and parses the TOML configuration file at the given path.
// It returns a descriptive error if the file does not exist or contains
// invalid TOML syntax.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file %q: %w", path, err)
	}

	var cfg Config
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse TOML in %q: %w", path, err)
	}

	return &cfg, nil
}

// Validate checks that all required configuration fields are populated and
// valid. It returns a descriptive error mentioning the offending field name
// when a check fails.
func Validate(cfg *Config) error {
	if strings.TrimSpace(cfg.S3.Endpoint) == "" {
		return fmt.Errorf("missing required field: s3.endpoint")
	}
	if strings.TrimSpace(cfg.S3.Bucket) == "" {
		return fmt.Errorf("missing required field: s3.bucket")
	}
	if strings.TrimSpace(cfg.S3.Region) == "" {
		return fmt.Errorf("missing required field: s3.region")
	}
	if strings.TrimSpace(cfg.S3.BackupName) == "" {
		return fmt.Errorf("missing required field: s3.backup_name")
	}
	if strings.Contains(cfg.S3.BackupName, "/") {
		return fmt.Errorf("invalid field s3.backup_name: must not contain slashes")
	}
	if strings.TrimSpace(cfg.Credentials.AccessKey) == "" {
		return fmt.Errorf("missing required field: credentials.access_key")
	}
	if strings.TrimSpace(cfg.Credentials.SecretKey) == "" {
		return fmt.Errorf("missing required field: credentials.secret_key")
	}
	return nil
}
