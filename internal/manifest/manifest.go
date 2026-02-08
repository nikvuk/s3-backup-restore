package manifest

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"s3-backup-restore/internal/s3client"
)

// Manifest records every file in a backup along with its MD5 checksum for
// integrity verification on restore.
type Manifest struct {
	BackupName string          `json:"backup_name"`
	Bucket     string          `json:"bucket"`
	CreatedAt  time.Time       `json:"created_at"`
	Files      []ManifestEntry `json:"files"`
}

// ManifestEntry represents a single file in the manifest.
type ManifestEntry struct {
	RelativePath string `json:"relative_path"`
	S3Key        string `json:"s3_key"`
	MD5          string `json:"md5"`
	SizeBytes    int64  `json:"size_bytes"`
}

// VerificationResult holds the result of verifying a single manifest entry
// against a restored local file.
type VerificationResult struct {
	RelativePath string
	ExpectedMD5  string
	ActualMD5    string
	Match        bool
	Error        error // non-nil if the file could not be read
}

// FileInfo carries information about a backed-up file for manifest generation.
// The MD5 is the hex digest computed during the upload pass.
type FileInfo struct {
	RelativePath string
	S3Key        string
	MD5          string
	SizeBytes    int64
}

// ComputeMD5 computes the MD5 hex digest of a local file by streaming from
// disk. It does not load the entire file into memory.
func ComputeMD5(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to open file %q for MD5 computation: %w", filePath, err)
	}
	defer f.Close()

	hash := md5.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", fmt.Errorf("failed to read file %q for MD5 computation: %w", filePath, err)
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Generate builds a Manifest from the given backup metadata and file list.
// It walks the provided files, using the pre-computed MD5 from each FileInfo
// (which was computed during the upload pass).
func Generate(backupName, bucket string, files []FileInfo) *Manifest {
	entries := make([]ManifestEntry, 0, len(files))
	for _, fi := range files {
		entries = append(entries, ManifestEntry{
			RelativePath: fi.RelativePath,
			S3Key:        fi.S3Key,
			MD5:          fi.MD5,
			SizeBytes:    fi.SizeBytes,
		})
	}

	return &Manifest{
		BackupName: backupName,
		Bucket:     bucket,
		CreatedAt:  time.Now().UTC(),
		Files:      entries,
	}
}

// GenerateFromDir walks the source directory and builds a Manifest by computing
// MD5 for each file on disk. S3 keys are derived using the backup name.
func GenerateFromDir(backupName, bucket, sourceDir string) (*Manifest, error) {
	var files []FileInfo

	err := filepath.WalkDir(sourceDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Skip directories — only include files.
		if d.IsDir() {
			return nil
		}

		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return fmt.Errorf("failed to compute relative path for %q: %w", path, err)
		}
		relPath = filepath.ToSlash(relPath)

		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("failed to stat %q: %w", path, err)
		}

		md5Hex, err := ComputeMD5(path)
		if err != nil {
			return err
		}

		files = append(files, FileInfo{
			RelativePath: relPath,
			S3Key:        s3client.BuildS3Key(backupName, relPath),
			MD5:          md5Hex,
			SizeBytes:    info.Size(),
		})

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to walk source directory %q: %w", sourceDir, err)
	}

	return Generate(backupName, bucket, files), nil
}

// Save writes the manifest to a JSON file at outputPath. It creates parent
// directories if they do not exist.
func Save(m *Manifest, outputPath string) error {
	dir := filepath.Dir(outputPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("failed to create directory %q for manifest: %w", dir, err)
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize manifest to JSON: %w", err)
	}

	if err := os.WriteFile(outputPath, data, 0o644); err != nil {
		return fmt.Errorf("failed to write manifest to %q: %w", outputPath, err)
	}

	return nil
}

// Load reads a manifest JSON file and returns the parsed Manifest struct.
func Load(manifestPath string) (*Manifest, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read manifest file %q: %w", manifestPath, err)
	}

	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("failed to parse manifest JSON from %q: %w", manifestPath, err)
	}

	return &m, nil
}

// Verify checks each manifest entry against the corresponding local file in
// targetDir. For each entry it computes the MD5 of the restored file and
// compares with the manifest. Returns a list of results indicating pass/fail
// per file.
func Verify(m *Manifest, targetDir string) []VerificationResult {
	results := make([]VerificationResult, 0, len(m.Files))

	for _, entry := range m.Files {
		localPath := filepath.Join(targetDir, filepath.FromSlash(entry.RelativePath))

		result := VerificationResult{
			RelativePath: entry.RelativePath,
			ExpectedMD5:  entry.MD5,
		}

		actualMD5, err := ComputeMD5(localPath)
		if err != nil {
			result.Error = fmt.Errorf("failed to verify %q: %w", entry.RelativePath, err)
			result.Match = false
		} else {
			result.ActualMD5 = actualMD5
			result.Match = actualMD5 == entry.MD5
		}

		results = append(results, result)
	}

	return results
}

// DefaultFileName generates the default manifest filename from the backup name.
// For example, "myproject" → "myproject.manifest.json".
func DefaultFileName(backupName string) string {
	return backupName + ".manifest.json"
}
