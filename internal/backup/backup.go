package backup

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"s3-backup-restore/internal/manifest"
	"s3-backup-restore/internal/s3client"
)

// ProgressCallback is called during backup operations to report progress.
// message is a human-readable status string (e.g. "3/17 — uploading: docs/readme.md").
type ProgressCallback func(message string)

// CheckExistingBackup checks whether objects already exist under the backup
// name in the S3 bucket. Returns whether they exist and the count.
func CheckExistingBackup(ctx context.Context, client s3client.S3ClientAPI, bucket, backupName string) (bool, int, error) {
	objects, err := client.ListObjects(ctx, bucket, backupName)
	if err != nil {
		return false, 0, fmt.Errorf("failed to check existing backup: %w", err)
	}
	return len(objects) > 0, len(objects), nil
}

// ClearBackup deletes all existing objects under the backup name before
// uploading. Reports progress via the callback.
func ClearBackup(ctx context.Context, client s3client.S3ClientAPI, bucket, backupName string, progressCb ProgressCallback) error {
	if progressCb != nil {
		progressCb(fmt.Sprintf("Deleting existing objects under %q...", backupName))
	}
	if err := client.DeleteAllWithPrefix(ctx, bucket, backupName); err != nil {
		return fmt.Errorf("failed to clear backup %q: %w", backupName, err)
	}
	if progressCb != nil {
		progressCb(fmt.Sprintf("Cleared all objects under %q", backupName))
	}
	return nil
}

// fileEntry holds information about a file to be uploaded during backup.
type fileEntry struct {
	localPath    string
	relativePath string // forward-slash separated
	sizeBytes    int64
}

// Backup performs a full backup of the source directory to S3. It walks the
// source directory, uploads files under the backup name, creates directory
// placeholders for empty directories, generates a manifest, and saves it.
//
// If selectedPaths is nil or empty, all files are backed up. Otherwise, only
// files whose relative paths (forward-slash) match or are under a selected path
// are included.
func Backup(ctx context.Context, client s3client.S3ClientAPI, bucket, backupName, sourceDir string, selectedPaths []string, manifestPath string, progressCb ProgressCallback) error {
	// Validate source directory exists.
	info, err := os.Stat(sourceDir)
	if err != nil {
		return fmt.Errorf("source directory %q does not exist: %w", sourceDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source path %q is not a directory", sourceDir)
	}

	// Build the set of selected paths for filtering.
	selectedSet := buildSelectedSet(selectedPaths)

	// First pass: collect files to upload and identify empty directories.
	var filesToUpload []fileEntry
	var emptyDirs []string

	dirHasFiles := make(map[string]bool)

	err = filepath.WalkDir(sourceDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return fmt.Errorf("failed to compute relative path for %q: %w", path, err)
		}
		relPath = filepath.ToSlash(relPath)

		// Skip the root directory itself.
		if relPath == "." {
			return nil
		}

		// Filter by selected paths if provided.
		if len(selectedSet) > 0 && !isSelected(relPath, selectedSet) {
			return nil
		}

		if d.IsDir() {
			return nil // Directories are handled below.
		}

		// Mark parent directories as having files.
		markParentDirs(relPath, dirHasFiles)

		fi, err := d.Info()
		if err != nil {
			return fmt.Errorf("failed to stat %q: %w", path, err)
		}

		filesToUpload = append(filesToUpload, fileEntry{
			localPath:    path,
			relativePath: relPath,
			sizeBytes:    fi.Size(),
		})

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to walk source directory %q: %w", sourceDir, err)
	}

	// Find empty directories.
	err = filepath.WalkDir(sourceDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		relPath = filepath.ToSlash(relPath)
		if relPath == "." {
			return nil
		}
		if len(selectedSet) > 0 && !isSelected(relPath, selectedSet) {
			return nil
		}
		if !dirHasFiles[relPath] {
			emptyDirs = append(emptyDirs, relPath)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to scan directories in %q: %w", sourceDir, err)
	}

	totalFiles := len(filesToUpload)
	if progressCb != nil {
		progressCb(fmt.Sprintf("Starting backup: %d files to upload", totalFiles))
	}

	// Upload files and collect manifest entries.
	var manifestFiles []manifest.FileInfo
	uploadedCount := 0

	for _, fe := range filesToUpload {
		s3Key := s3client.BuildS3Key(backupName, fe.relativePath)

		if progressCb != nil {
			progressCb(fmt.Sprintf("%d/%d — uploading: %s", uploadedCount+1, totalFiles, fe.relativePath))
		}

		md5Hex, err := client.UploadFile(ctx, bucket, s3Key, fe.localPath)
		if err != nil {
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ %s — upload failed: %v", fe.relativePath, err))
			}
			// Continue with remaining files.
			uploadedCount++
			continue
		}

		if progressCb != nil {
			progressCb(fmt.Sprintf("✓ %s", fe.relativePath))
		}

		manifestFiles = append(manifestFiles, manifest.FileInfo{
			RelativePath: fe.relativePath,
			S3Key:        s3Key,
			MD5:          md5Hex,
			SizeBytes:    fe.sizeBytes,
		})
		uploadedCount++
	}

	// Upload empty directory placeholders (zero-byte objects with trailing /).
	for _, dir := range emptyDirs {
		s3Key := s3client.BuildS3Key(backupName, dir+"/")
		_, err := client.UploadFile(ctx, bucket, s3Key, os.DevNull)
		if err != nil {
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ %s/ — directory placeholder failed: %v", dir, err))
			}
		}
	}

	// Generate and save manifest.
	m := manifest.Generate(backupName, bucket, manifestFiles)
	if err := manifest.Save(m, manifestPath); err != nil {
		return fmt.Errorf("failed to save manifest: %w", err)
	}

	if progressCb != nil {
		progressCb(fmt.Sprintf("Backup complete: %d/%d files uploaded. Manifest saved to %s", len(manifestFiles), totalFiles, manifestPath))
	}

	return nil
}

// BackupIncremental performs an incremental backup by comparing local files
// against an existing manifest. Only new or modified files are uploaded;
// files that no longer exist locally are deleted from S3. The manifest is
// updated accordingly.
func BackupIncremental(ctx context.Context, client s3client.S3ClientAPI, bucket, backupName, sourceDir string, selectedPaths []string, manifestPath string, existingManifest *manifest.Manifest, progressCb ProgressCallback) error {
	// Validate source directory exists.
	info, err := os.Stat(sourceDir)
	if err != nil {
		return fmt.Errorf("source directory %q does not exist: %w", sourceDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source path %q is not a directory", sourceDir)
	}

	selectedSet := buildSelectedSet(selectedPaths)

	// Build a map of existing manifest entries by relative path.
	existingEntries := make(map[string]manifest.ManifestEntry, len(existingManifest.Files))
	for _, entry := range existingManifest.Files {
		existingEntries[entry.RelativePath] = entry
	}

	// Diff phase: walk local files and compare against manifest.
	var uploadList []fileEntry
	var skipList []string
	localFiles := make(map[string]bool)

	dirHasFiles := make(map[string]bool)

	err = filepath.WalkDir(sourceDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		relPath = filepath.ToSlash(relPath)
		if relPath == "." {
			return nil
		}
		if len(selectedSet) > 0 && !isSelected(relPath, selectedSet) {
			return nil
		}
		if d.IsDir() {
			return nil
		}

		markParentDirs(relPath, dirHasFiles)
		localFiles[relPath] = true

		fi, err := d.Info()
		if err != nil {
			return fmt.Errorf("failed to stat %q: %w", path, err)
		}

		// Compute MD5 for diff comparison.
		md5Hex, err := manifest.ComputeMD5(path)
		if err != nil {
			return fmt.Errorf("failed to compute MD5 for %q: %w", path, err)
		}

		if entry, exists := existingEntries[relPath]; exists && entry.MD5 == md5Hex {
			// File unchanged — skip.
			skipList = append(skipList, relPath)
		} else {
			// File is new or modified — add to upload list.
			uploadList = append(uploadList, fileEntry{
				localPath:    path,
				relativePath: relPath,
				sizeBytes:    fi.Size(),
			})
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to walk source directory %q: %w", sourceDir, err)
	}

	// Delete phase: find manifest entries not in local files.
	var deleteList []manifest.ManifestEntry
	for _, entry := range existingManifest.Files {
		if !localFiles[entry.RelativePath] {
			deleteList = append(deleteList, entry)
		}
	}

	if progressCb != nil {
		progressCb(fmt.Sprintf("Incremental diff: %d to upload, %d unchanged, %d to delete",
			len(uploadList), len(skipList), len(deleteList)))
	}

	// Delete S3 objects for deleted files.
	for _, entry := range deleteList {
		if err := client.DeleteObject(ctx, bucket, entry.S3Key); err != nil {
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ delete %s failed: %v", entry.RelativePath, err))
			}
		} else if progressCb != nil {
			progressCb(fmt.Sprintf("✓ deleted: %s", entry.RelativePath))
		}
	}

	// Upload phase: upload only new/modified files.
	totalUpload := len(uploadList)
	var newManifestFiles []manifest.FileInfo
	uploadedCount := 0

	for _, fe := range uploadList {
		s3Key := s3client.BuildS3Key(backupName, fe.relativePath)

		if progressCb != nil {
			progressCb(fmt.Sprintf("%d/%d — uploading: %s", uploadedCount+1, totalUpload, fe.relativePath))
		}

		md5Hex, err := client.UploadFile(ctx, bucket, s3Key, fe.localPath)
		if err != nil {
			if progressCb != nil {
				progressCb(fmt.Sprintf("✗ %s — upload failed: %v", fe.relativePath, err))
			}
			uploadedCount++
			continue
		}

		if progressCb != nil {
			progressCb(fmt.Sprintf("✓ %s", fe.relativePath))
		}

		newManifestFiles = append(newManifestFiles, manifest.FileInfo{
			RelativePath: fe.relativePath,
			S3Key:        s3Key,
			MD5:          md5Hex,
			SizeBytes:    fe.sizeBytes,
		})
		uploadedCount++
	}

	// Create directory placeholders for new subdirectories.
	err = filepath.WalkDir(sourceDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.IsDir() {
			return walkErr
		}
		relPath, _ := filepath.Rel(sourceDir, path)
		relPath = filepath.ToSlash(relPath)
		if relPath == "." {
			return nil
		}
		if len(selectedSet) > 0 && !isSelected(relPath, selectedSet) {
			return nil
		}
		if !dirHasFiles[relPath] {
			// Empty dir — create placeholder if it doesn't already exist.
			s3Key := s3client.BuildS3Key(backupName, relPath+"/")
			client.UploadFile(ctx, bucket, s3Key, os.DevNull)
		}
		return nil
	})
	// Ignore directory placeholder errors.

	// Build updated manifest: keep unchanged entries, add new/updated, remove deleted.
	deletedSet := make(map[string]bool, len(deleteList))
	for _, entry := range deleteList {
		deletedSet[entry.RelativePath] = true
	}

	uploadedSet := make(map[string]bool, len(newManifestFiles))
	for _, fi := range newManifestFiles {
		uploadedSet[fi.RelativePath] = true
	}

	var updatedFiles []manifest.FileInfo

	// Keep unchanged entries from existing manifest.
	for _, entry := range existingManifest.Files {
		if deletedSet[entry.RelativePath] || uploadedSet[entry.RelativePath] {
			continue
		}
		updatedFiles = append(updatedFiles, manifest.FileInfo{
			RelativePath: entry.RelativePath,
			S3Key:        entry.S3Key,
			MD5:          entry.MD5,
			SizeBytes:    entry.SizeBytes,
		})
	}

	// Add new/updated entries.
	updatedFiles = append(updatedFiles, newManifestFiles...)

	// Generate and save updated manifest.
	m := manifest.Generate(backupName, bucket, updatedFiles)
	if err := manifest.Save(m, manifestPath); err != nil {
		return fmt.Errorf("failed to save manifest: %w", err)
	}

	if progressCb != nil {
		progressCb(fmt.Sprintf("Incremental backup complete: %d uploaded, %d unchanged, %d deleted. Manifest saved to %s",
			len(newManifestFiles), len(skipList), len(deleteList), manifestPath))
	}

	return nil
}

// buildSelectedSet normalizes selected paths into a set for quick lookup.
func buildSelectedSet(selectedPaths []string) map[string]bool {
	if len(selectedPaths) == 0 {
		return nil
	}
	set := make(map[string]bool, len(selectedPaths))
	for _, p := range selectedPaths {
		set[filepath.ToSlash(p)] = true
	}
	return set
}

// isSelected checks if a relative path matches or is under any selected path.
func isSelected(relPath string, selectedSet map[string]bool) bool {
	if selectedSet[relPath] {
		return true
	}
	// Check if the path is under a selected directory.
	for sel := range selectedSet {
		if strings.HasPrefix(relPath, sel+"/") {
			return true
		}
	}
	// Check if a selected path is under this directory.
	for sel := range selectedSet {
		if strings.HasPrefix(sel, relPath+"/") {
			return true
		}
	}
	return false
}

// markParentDirs marks all parent directories of a file path as having files.
func markParentDirs(relPath string, dirHasFiles map[string]bool) {
	dir := relPath
	for {
		dir = filepath.ToSlash(filepath.Dir(dir))
		if dir == "." || dir == "" {
			break
		}
		dirHasFiles[dir] = true
	}
}
