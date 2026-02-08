package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"s3-backup-restore/internal/manifest"
	"s3-backup-restore/internal/s3client"
)

// ---------------------------------------------------------------------------
// Mock S3 Client
// ---------------------------------------------------------------------------

type MockS3Client struct {
	UploadedFiles     map[string]string // key -> localPath
	UploadHandler     func(ctx context.Context, bucket, key, localPath string) (string, error)
	DownloadHandler   func(ctx context.Context, bucket, key, localPath string) error
	ListObjectsResult []s3client.ObjectInfo
	ListObjectsErr    error
	UploadErr         error
	DownloadErr       error
	DeletedKeys       []string
	DeleteAllCalled   bool
	DeleteAllPrefix   string
}

func NewMockS3Client() *MockS3Client {
	return &MockS3Client{
		UploadedFiles: make(map[string]string),
	}
}

func (m *MockS3Client) UploadFile(ctx context.Context, bucket, key, localPath string) (string, error) {
	if m.UploadHandler != nil {
		return m.UploadHandler(ctx, bucket, key, localPath)
	}
	if m.UploadErr != nil {
		return "", m.UploadErr
	}
	m.UploadedFiles[key] = localPath
	// Compute actual MD5 if it's a real file, otherwise return fake.
	md5Hex, err := manifest.ComputeMD5(localPath)
	if err != nil {
		// For /dev/null or non-existent, return empty-file MD5.
		return "d41d8cd98f00b204e9800998ecf8427e", nil
	}
	return md5Hex, nil
}

func (m *MockS3Client) DownloadFile(ctx context.Context, bucket, key, localPath string) error {
	if m.DownloadHandler != nil {
		return m.DownloadHandler(ctx, bucket, key, localPath)
	}
	return m.DownloadErr
}

func (m *MockS3Client) ListObjects(ctx context.Context, bucket, prefix string) ([]s3client.ObjectInfo, error) {
	return m.ListObjectsResult, m.ListObjectsErr
}

func (m *MockS3Client) DeleteObject(ctx context.Context, bucket, key string) error {
	m.DeletedKeys = append(m.DeletedKeys, key)
	return nil
}

func (m *MockS3Client) DeleteAllWithPrefix(ctx context.Context, bucket, prefix string) error {
	m.DeleteAllCalled = true
	m.DeleteAllPrefix = prefix
	return nil
}

// ---------------------------------------------------------------------------
// Helper: create source directory with files
// ---------------------------------------------------------------------------

func createSourceDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	os.WriteFile(filepath.Join(dir, "file1.txt"), []byte("hello world"), 0o644)
	os.MkdirAll(filepath.Join(dir, "subdir"), 0o755)
	os.WriteFile(filepath.Join(dir, "subdir", "file2.txt"), []byte("nested content"), 0o644)

	return dir
}

func createSourceDirWithEmptyDir(t *testing.T) string {
	t.Helper()
	dir := createSourceDir(t)
	os.MkdirAll(filepath.Join(dir, "empty_dir"), 0o755)
	return dir
}

// collectProgress captures progress messages.
func collectProgress() (ProgressCallback, *[]string) {
	var messages []string
	cb := func(msg string) {
		messages = append(messages, msg)
	}
	return cb, &messages
}

// ---------------------------------------------------------------------------
// Backup tests (full mode)
// ---------------------------------------------------------------------------

func TestBackup_AllFiles(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should have uploaded 2 files.
	if len(mock.UploadedFiles) != 2 {
		t.Errorf("expected 2 uploaded files, got %d: %v", len(mock.UploadedFiles), mock.UploadedFiles)
	}

	// Verify correct S3 keys.
	if _, ok := mock.UploadedFiles["testbackup/file1.txt"]; !ok {
		t.Error("expected key testbackup/file1.txt to be uploaded")
	}
	if _, ok := mock.UploadedFiles["testbackup/subdir/file2.txt"]; !ok {
		t.Error("expected key testbackup/subdir/file2.txt to be uploaded")
	}
}

func TestBackup_SelectedFiles(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir,
		[]string{"file1.txt"}, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(mock.UploadedFiles) != 1 {
		t.Errorf("expected 1 uploaded file, got %d: %v", len(mock.UploadedFiles), mock.UploadedFiles)
	}
	if _, ok := mock.UploadedFiles["testbackup/file1.txt"]; !ok {
		t.Error("expected key testbackup/file1.txt to be uploaded")
	}
}

func TestBackup_WithBackupName(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "myproject", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	for key := range mock.UploadedFiles {
		if !strings.HasPrefix(key, "myproject/") {
			t.Errorf("S3 key %q should start with 'myproject/'", key)
		}
	}
}

func TestBackup_EmptyDirectory(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDirWithEmptyDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should have a directory placeholder for empty_dir.
	if _, ok := mock.UploadedFiles["testbackup/empty_dir/"]; !ok {
		t.Error("expected directory placeholder testbackup/empty_dir/ to be uploaded")
	}
}

func TestBackup_NestedDirectories(t *testing.T) {
	mock := NewMockS3Client()
	dir := t.TempDir()

	// Create deeply nested structure.
	os.MkdirAll(filepath.Join(dir, "a", "b", "c"), 0o755)
	os.WriteFile(filepath.Join(dir, "a", "b", "c", "deep.txt"), []byte("deep"), 0o644)
	os.WriteFile(filepath.Join(dir, "a", "top.txt"), []byte("top"), 0o644)

	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "proj", dir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if _, ok := mock.UploadedFiles["proj/a/b/c/deep.txt"]; !ok {
		t.Error("expected deeply nested file to be uploaded")
	}
	if _, ok := mock.UploadedFiles["proj/a/top.txt"]; !ok {
		t.Error("expected top-level nested file to be uploaded")
	}
}

func TestBackup_ProgressCallback(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")
	cb, messages := collectProgress()

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(*messages) == 0 {
		t.Error("expected progress messages, got none")
	}

	// Should have "uploading:" messages.
	hasUpload := false
	for _, msg := range *messages {
		if strings.Contains(msg, "uploading:") {
			hasUpload = true
			break
		}
	}
	if !hasUpload {
		t.Error("expected at least one 'uploading:' message in progress")
	}
}

func TestBackup_UploadError(t *testing.T) {
	mock := NewMockS3Client()
	mock.UploadErr = errors.New("S3 upload failed")
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")
	cb, messages := collectProgress()

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, cb)
	// Should not return error — failures are logged, operation continues.
	if err != nil {
		t.Fatalf("expected no fatal error, got: %v", err)
	}

	// Should have error messages in progress.
	hasError := false
	for _, msg := range *messages {
		if strings.Contains(msg, "upload failed") {
			hasError = true
			break
		}
	}
	if !hasError {
		t.Error("expected error message in progress for failed upload")
	}
}

func TestBackup_UploadRetrySuccess(t *testing.T) {
	callCount := 0
	mock := NewMockS3Client()
	mock.UploadHandler = func(ctx context.Context, bucket, key, localPath string) (string, error) {
		callCount++
		// The mock handler always succeeds (retry is in the s3client layer).
		mock.UploadedFiles[key] = localPath
		return "d41d8cd98f00b204e9800998ecf8427e", nil
	}
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if callCount != 2 {
		t.Errorf("expected 2 upload calls, got %d", callCount)
	}
}

func TestBackup_EmptySourceDir(t *testing.T) {
	mock := NewMockS3Client()
	dir := t.TempDir() // Empty directory.
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", dir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(mock.UploadedFiles) != 0 {
		t.Errorf("expected no uploads for empty source, got %d", len(mock.UploadedFiles))
	}
}

func TestBackup_SourceDirNotExist(t *testing.T) {
	mock := NewMockS3Client()
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", "/nonexistent/path", nil, manifestPath, nil)
	if err == nil {
		t.Fatal("expected error for non-existent source dir, got nil")
	}
}

// ---------------------------------------------------------------------------
// CheckExistingBackup tests
// ---------------------------------------------------------------------------

func TestCheckExistingBackup_ObjectsExist(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/file1.txt", SizeBytes: 100},
		{Key: "backup/file2.txt", SizeBytes: 200},
	}

	exists, count, err := CheckExistingBackup(context.Background(), mock, "bucket", "backup")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if !exists {
		t.Error("expected exists=true")
	}
	if count != 2 {
		t.Errorf("expected count=2, got %d", count)
	}
}

func TestCheckExistingBackup_NoObjects(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = nil

	exists, count, err := CheckExistingBackup(context.Background(), mock, "bucket", "backup")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if exists {
		t.Error("expected exists=false")
	}
	if count != 0 {
		t.Errorf("expected count=0, got %d", count)
	}
}

// ---------------------------------------------------------------------------
// ClearBackup tests
// ---------------------------------------------------------------------------

func TestClearBackup_DeletesAllObjects(t *testing.T) {
	mock := NewMockS3Client()
	cb, _ := collectProgress()

	err := ClearBackup(context.Background(), mock, "bucket", "mybackup", cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if !mock.DeleteAllCalled {
		t.Error("expected DeleteAllWithPrefix to be called")
	}
	if mock.DeleteAllPrefix != "mybackup" {
		t.Errorf("expected prefix %q, got %q", "mybackup", mock.DeleteAllPrefix)
	}
}

// ---------------------------------------------------------------------------
// Manifest generation tests
// ---------------------------------------------------------------------------

func TestBackup_GeneratesManifest(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Manifest file should exist.
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		t.Fatal("expected manifest file to exist")
	}
}

func TestBackup_ManifestContainsAllFiles(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	m, err := manifest.Load(manifestPath)
	if err != nil {
		t.Fatalf("failed to load manifest: %v", err)
	}

	if len(m.Files) != 2 {
		t.Fatalf("expected 2 manifest entries, got %d", len(m.Files))
	}

	paths := make(map[string]bool)
	for _, entry := range m.Files {
		paths[entry.RelativePath] = true
	}
	if !paths["file1.txt"] {
		t.Error("expected manifest to contain file1.txt")
	}
	if !paths["subdir/file2.txt"] {
		t.Error("expected manifest to contain subdir/file2.txt")
	}
}

func TestBackup_ManifestMD5Checksums(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	err := Backup(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	m, err := manifest.Load(manifestPath)
	if err != nil {
		t.Fatalf("failed to load manifest: %v", err)
	}

	for _, entry := range m.Files {
		if entry.MD5 == "" {
			t.Errorf("expected non-empty MD5 for %q", entry.RelativePath)
		}
		// Verify MD5 matches actual file content.
		localPath := filepath.Join(sourceDir, filepath.FromSlash(entry.RelativePath))
		actualMD5, err := manifest.ComputeMD5(localPath)
		if err != nil {
			t.Fatalf("failed to compute MD5 for %q: %v", localPath, err)
		}
		if entry.MD5 != actualMD5 {
			t.Errorf("MD5 mismatch for %q: manifest=%q, actual=%q", entry.RelativePath, entry.MD5, actualMD5)
		}
	}
}

// ---------------------------------------------------------------------------
// Incremental backup tests
// ---------------------------------------------------------------------------

func TestBackup_Incremental_SkipsUnchanged(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	// Compute current MD5 of file1.txt.
	md5File1, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "file1.txt"))
	md5File2, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "subdir", "file2.txt"))

	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: md5File1, SizeBytes: 11},
			{RelativePath: "subdir/file2.txt", S3Key: "testbackup/subdir/file2.txt", MD5: md5File2, SizeBytes: 14},
		},
	}

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// No files should be uploaded since nothing changed.
	if len(mock.UploadedFiles) != 0 {
		t.Errorf("expected 0 uploads for unchanged files, got %d: %v", len(mock.UploadedFiles), mock.UploadedFiles)
	}
}

func TestBackup_Incremental_UploadsModified(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	md5File2, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "subdir", "file2.txt"))

	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: "old_md5_different", SizeBytes: 11},
			{RelativePath: "subdir/file2.txt", S3Key: "testbackup/subdir/file2.txt", MD5: md5File2, SizeBytes: 14},
		},
	}

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Only file1.txt should be uploaded (modified).
	if len(mock.UploadedFiles) != 1 {
		t.Errorf("expected 1 upload for modified file, got %d: %v", len(mock.UploadedFiles), mock.UploadedFiles)
	}
	if _, ok := mock.UploadedFiles["testbackup/file1.txt"]; !ok {
		t.Error("expected testbackup/file1.txt to be uploaded")
	}
}

func TestBackup_Incremental_UploadsNew(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	// Existing manifest only has file1.txt — file2.txt is "new".
	md5File1, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "file1.txt"))

	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: md5File1, SizeBytes: 11},
		},
	}

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Only subdir/file2.txt should be uploaded (new).
	if len(mock.UploadedFiles) != 1 {
		t.Errorf("expected 1 upload for new file, got %d: %v", len(mock.UploadedFiles), mock.UploadedFiles)
	}
	if _, ok := mock.UploadedFiles["testbackup/subdir/file2.txt"]; !ok {
		t.Error("expected testbackup/subdir/file2.txt to be uploaded")
	}
}

func TestBackup_Incremental_DeletesRemoved(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	md5File1, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "file1.txt"))
	md5File2, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "subdir", "file2.txt"))

	// Manifest has an extra file that no longer exists locally.
	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: md5File1, SizeBytes: 11},
			{RelativePath: "subdir/file2.txt", S3Key: "testbackup/subdir/file2.txt", MD5: md5File2, SizeBytes: 14},
			{RelativePath: "old_file.txt", S3Key: "testbackup/old_file.txt", MD5: "oldmd5", SizeBytes: 50},
		},
	}

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should have deleted the old file.
	found := false
	for _, key := range mock.DeletedKeys {
		if key == "testbackup/old_file.txt" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected testbackup/old_file.txt to be deleted, deleted keys: %v", mock.DeletedKeys)
	}
}

func TestBackup_Incremental_UpdatesManifest(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	md5File1, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "file1.txt"))

	// file1 unchanged, file2 is new, old_file is deleted.
	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: md5File1, SizeBytes: 11},
			{RelativePath: "old_file.txt", S3Key: "testbackup/old_file.txt", MD5: "oldmd5", SizeBytes: 50},
		},
	}

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	m, err := manifest.Load(manifestPath)
	if err != nil {
		t.Fatalf("failed to load manifest: %v", err)
	}

	// Should have 2 entries: file1.txt (unchanged) + subdir/file2.txt (new).
	// old_file.txt should be removed.
	if len(m.Files) != 2 {
		t.Fatalf("expected 2 manifest entries, got %d", len(m.Files))
	}

	paths := make(map[string]bool)
	for _, e := range m.Files {
		paths[e.RelativePath] = true
	}
	if !paths["file1.txt"] {
		t.Error("expected file1.txt in updated manifest")
	}
	if !paths["subdir/file2.txt"] {
		t.Error("expected subdir/file2.txt in updated manifest")
	}
	if paths["old_file.txt"] {
		t.Error("old_file.txt should NOT be in updated manifest")
	}
}

func TestBackup_Incremental_ProgressCountsOnlyUploads(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	md5File1, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "file1.txt"))

	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: md5File1, SizeBytes: 11},
			{RelativePath: "old_file.txt", S3Key: "testbackup/old_file.txt", MD5: "old", SizeBytes: 50},
		},
	}

	cb, messages := collectProgress()

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Progress should show "1/1" for the single uploaded file (subdir/file2.txt),
	// not count unchanged (file1.txt) or deleted (old_file.txt).
	hasCorrectProgress := false
	for _, msg := range *messages {
		if strings.Contains(msg, "1/1") && strings.Contains(msg, "uploading:") {
			hasCorrectProgress = true
			break
		}
	}
	if !hasCorrectProgress {
		t.Errorf("expected progress showing 1/1 for upload, got messages: %v", *messages)
	}
}

func TestBackup_Incremental_CreatesNewDirPlaceholders(t *testing.T) {
	mock := NewMockS3Client()
	sourceDir := createSourceDirWithEmptyDir(t)
	manifestPath := filepath.Join(t.TempDir(), "test.manifest.json")

	md5File1, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "file1.txt"))
	md5File2, _ := manifest.ComputeMD5(filepath.Join(sourceDir, "subdir", "file2.txt"))

	existingManifest := &manifest.Manifest{
		BackupName: "testbackup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "testbackup/file1.txt", MD5: md5File1, SizeBytes: 11},
			{RelativePath: "subdir/file2.txt", S3Key: "testbackup/subdir/file2.txt", MD5: md5File2, SizeBytes: 14},
		},
	}

	err := BackupIncremental(context.Background(), mock, "bucket", "testbackup", sourceDir, nil, manifestPath, existingManifest, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should have created placeholder for empty_dir.
	if _, ok := mock.UploadedFiles["testbackup/empty_dir/"]; !ok {
		t.Error("expected directory placeholder testbackup/empty_dir/ to be uploaded")
	}
}
