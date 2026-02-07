package config

import (
	"strings"
	"testing"
)

// helper that returns a fully populated, valid Config.
func validConfig() *Config {
	return &Config{
		S3: S3Config{
			Endpoint:   "https://s3.example.com",
			Bucket:     "test-bucket",
			Region:     "us-east-1",
			BackupName: "testbackup",
		},
		Credentials: CredentialsConfig{
			AccessKey: "test-access-key",
			SecretKey: "test-secret-key",
		},
	}
}

// ---------------------------------------------------------------------------
// Load tests
// ---------------------------------------------------------------------------

func TestLoad_ValidConfig(t *testing.T) {
	cfg, err := Load("../../testdata/valid.toml")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if cfg.S3.Endpoint != "https://s3.example.com" {
		t.Errorf("expected endpoint %q, got %q", "https://s3.example.com", cfg.S3.Endpoint)
	}
	if cfg.S3.Bucket != "test-bucket" {
		t.Errorf("expected bucket %q, got %q", "test-bucket", cfg.S3.Bucket)
	}
	if cfg.S3.Region != "us-east-1" {
		t.Errorf("expected region %q, got %q", "us-east-1", cfg.S3.Region)
	}
	if cfg.Credentials.AccessKey != "test-access-key" {
		t.Errorf("expected access_key %q, got %q", "test-access-key", cfg.Credentials.AccessKey)
	}
	if cfg.Credentials.SecretKey != "test-secret-key" {
		t.Errorf("expected secret_key %q, got %q", "test-secret-key", cfg.Credentials.SecretKey)
	}
}

func TestLoad_ValidConfig_WithBackupName(t *testing.T) {
	cfg, err := Load("../../testdata/valid.toml")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if cfg.S3.BackupName != "testbackup" {
		t.Errorf("expected backup_name %q, got %q", "testbackup", cfg.S3.BackupName)
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := Load("../../testdata/nonexistent.toml")
	if err == nil {
		t.Fatal("expected error for non-existent file, got nil")
	}
	if !strings.Contains(err.Error(), "nonexistent.toml") {
		t.Errorf("error should mention the file path, got: %v", err)
	}
}

func TestLoad_MalformedTOML(t *testing.T) {
	_, err := Load("../../testdata/invalid.toml")
	if err == nil {
		t.Fatal("expected error for malformed TOML, got nil")
	}
}

// ---------------------------------------------------------------------------
// Validate tests
// ---------------------------------------------------------------------------

func TestValidate_AllFieldsPresent(t *testing.T) {
	cfg := validConfig()
	if err := Validate(cfg); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
}

func TestValidate_MissingEndpoint(t *testing.T) {
	cfg := validConfig()
	cfg.S3.Endpoint = ""
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for missing endpoint, got nil")
	}
	if !strings.Contains(err.Error(), "endpoint") {
		t.Errorf("error should mention 'endpoint', got: %v", err)
	}
}

func TestValidate_MissingBucket(t *testing.T) {
	cfg := validConfig()
	cfg.S3.Bucket = ""
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for missing bucket, got nil")
	}
	if !strings.Contains(err.Error(), "bucket") {
		t.Errorf("error should mention 'bucket', got: %v", err)
	}
}

func TestValidate_MissingRegion(t *testing.T) {
	cfg := validConfig()
	cfg.S3.Region = ""
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for missing region, got nil")
	}
	if !strings.Contains(err.Error(), "region") {
		t.Errorf("error should mention 'region', got: %v", err)
	}
}

func TestValidate_MissingBackupName(t *testing.T) {
	cfg := validConfig()
	cfg.S3.BackupName = ""
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for missing backup_name, got nil")
	}
	if !strings.Contains(err.Error(), "backup_name") {
		t.Errorf("error should mention 'backup_name', got: %v", err)
	}
}

func TestValidate_BackupNameWithSlashes(t *testing.T) {
	cfg := validConfig()
	cfg.S3.BackupName = "some/backup/name"
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for backup_name with slashes, got nil")
	}
	if !strings.Contains(err.Error(), "backup_name") {
		t.Errorf("error should mention 'backup_name', got: %v", err)
	}
	if !strings.Contains(err.Error(), "slash") {
		t.Errorf("error should mention slashes, got: %v", err)
	}
}

func TestValidate_MissingAccessKey(t *testing.T) {
	cfg := validConfig()
	cfg.Credentials.AccessKey = ""
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for missing access_key, got nil")
	}
	if !strings.Contains(err.Error(), "access_key") {
		t.Errorf("error should mention 'access_key', got: %v", err)
	}
}

func TestValidate_MissingSecretKey(t *testing.T) {
	cfg := validConfig()
	cfg.Credentials.SecretKey = ""
	err := Validate(cfg)
	if err == nil {
		t.Fatal("expected error for missing secret_key, got nil")
	}
	if !strings.Contains(err.Error(), "secret_key") {
		t.Errorf("error should mention 'secret_key', got: %v", err)
	}
}
