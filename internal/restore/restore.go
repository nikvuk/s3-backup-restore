package restore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"s3-backup-restore/internal/manifest"
	"s3-backup-restore/internal/s3client"
)

// ProgressCallback is called during restore operations to report progress.
// message is a human-readable status string (e.g. "7/20 — downloading: images/photo2.png").
type ProgressCallback func(message string)

// Restore downloads all objects from S3 under the configured backup name to
// the local target directory. Directory placeholder objects (keys ending with /)
// are handled by creating the directory without downloading content. After
// download, if a manifest path is provided, integrity verification is performed.
func Restore(ctx context.Context, client s3client.S3ClientAPI, bucket, backupName, targetDir, manifestPath string, progressCb ProgressCallback) error {
	// Ensure target directory exists.
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("failed to create target directory %q: %w", targetDir, err)
	}

	// List all objects under the backup name.
	if progressCb != nil {
		progressCb(fmt.Sprintf("Listing objects under %q...", backupName))
	}

	objects, err := client.ListObjects(ctx, bucket, backupName)
	if err != nil {
		return fmt.Errorf("failed to list objects for restore: %w", err)
	}

	if len(objects) == 0 {
		if progressCb != nil {
			progressCb("No objects found under backup name. Nothing to restore.")
		}
		return nil
	}

	// Count total non-directory objects for progress tracking.
	totalFiles := 0
	for _, obj := range objects {
		if !strings.HasSuffix(obj.Key, "/") {
			totalFiles++
		}
	}

	if progressCb != nil {
		progressCb(fmt.Sprintf("Found %d objects (%d files, %d directory placeholders)",
			len(objects), totalFiles, len(objects)-totalFiles))
	}

	// Download each object.
	fileCount := 0
	for _, obj := range objects {
		// Strip backup name from key to derive local relative path.
		relPath := s3client.StripBackupName(backupName, obj.Key)
		localPath := filepath.Join(targetDir, filepath.FromSlash(relPath))

		// Always create parent directories.
		parentDir := filepath.Dir(localPath)
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ failed to create directory %q: %v", parentDir, err))
			}
			continue
		}

		// Handle directory placeholder objects.
		if strings.HasSuffix(obj.Key, "/") {
			if err := os.MkdirAll(localPath, 0o755); err != nil {
				if progressCb != nil {
					progressCb(fmt.Sprintf("✗ failed to create directory %q: %v", localPath, err))
				}
			}
			// Do not increment progress for directory placeholders.
			continue
		}

		fileCount++
		if progressCb != nil {
			progressCb(fmt.Sprintf("%d/%d — downloading: %s", fileCount, totalFiles, relPath))
		}

		err := client.DownloadFile(ctx, bucket, obj.Key, localPath)
		if err != nil {
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ %s — download failed: %v", relPath, err))
			}
			// Continue with remaining files.
			continue
		}

		if progressCb != nil {
			progressCb(fmt.Sprintf("✓ %s", relPath))
		}
	}

	if progressCb != nil {
		progressCb(fmt.Sprintf("Download complete: %d/%d files processed", fileCount, totalFiles))
	}

	// Post-restore manifest verification.
	if manifestPath != "" {
		if err := verifyManifest(manifestPath, targetDir, progressCb); err != nil {
			// Verification errors are reported but don't fail the restore.
			if progressCb != nil {
				progressCb(fmt.Sprintf("Manifest verification error: %v", err))
			}
		}
	}

	return nil
}

// verifyManifest loads the manifest file and verifies the MD5 of each restored
// file against the manifest entries. Results are reported via the progress callback.
func verifyManifest(manifestPath, targetDir string, progressCb ProgressCallback) error {
	if progressCb != nil {
		progressCb("── Manifest Verification ──")
	}

	m, err := manifest.Load(manifestPath)
	if err != nil {
		return fmt.Errorf("failed to load manifest: %w", err)
	}

	results := manifest.Verify(m, targetDir)

	passCount := 0
	failCount := 0

	for _, r := range results {
		if r.Error != nil {
			failCount++
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ %s  %v", r.RelativePath, r.Error))
			}
		} else if r.Match {
			passCount++
			if progressCb != nil {
				progressCb(fmt.Sprintf("✓ %s  MD5 OK", r.RelativePath))
			}
		} else {
			failCount++
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ %s  MD5 MISMATCH (expected=%s, actual=%s)",
					r.RelativePath, r.ExpectedMD5, r.ActualMD5))
			}
		}
	}

	if progressCb != nil {
		progressCb(fmt.Sprintf("Summary: %d/%d files verified OK", passCount, len(results)))
		if failCount > 0 {
			progressCb(fmt.Sprintf("WARNING: %d files with checksum mismatches or errors", failCount))
		}
	}

	return nil
}
