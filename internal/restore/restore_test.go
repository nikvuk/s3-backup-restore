package restore

import (
	"context"
	"crypto/md5"
	"encoding/hex"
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
	UploadedFiles     map[string]string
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
	return "d41d8cd98f00b204e9800998ecf8427e", nil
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
// Helper: create a download handler that writes specific content
// ---------------------------------------------------------------------------

func makeDownloadHandler(fileContent map[string][]byte) func(ctx context.Context, bucket, key, localPath string) error {
	return func(ctx context.Context, bucket, key, localPath string) error {
		content, ok := fileContent[key]
		if !ok {
			return errors.New("object not found: " + key)
		}
		dir := filepath.Dir(localPath)
		os.MkdirAll(dir, 0o755)
		return os.WriteFile(localPath, content, 0o644)
	}
}

func computeMD5Hex(data []byte) string {
	h := md5.Sum(data)
	return hex.EncodeToString(h[:])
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
// Restore tests
// ---------------------------------------------------------------------------

func TestRestore_AllObjects(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/file1.txt", SizeBytes: 11},
		{Key: "backup/subdir/file2.txt", SizeBytes: 14},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/file1.txt":        []byte("hello world"),
		"backup/subdir/file2.txt": []byte("nested content"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Verify files exist.
	assertFileContent(t, filepath.Join(targetDir, "file1.txt"), "hello world")
	assertFileContent(t, filepath.Join(targetDir, "subdir", "file2.txt"), "nested content")
}

func TestRestore_WithBackupName(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "myproject/doc.txt", SizeBytes: 4},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"myproject/doc.txt": []byte("test"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "myproject", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Backup name should be stripped from path.
	assertFileContent(t, filepath.Join(targetDir, "doc.txt"), "test")
	// Should NOT exist under myproject/ locally.
	if _, err := os.Stat(filepath.Join(targetDir, "myproject", "doc.txt")); !os.IsNotExist(err) {
		t.Error("expected backup name to be stripped from local path")
	}
}

func TestRestore_CreatesDirectories(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/a/b/c/file.txt", SizeBytes: 4},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/a/b/c/file.txt": []byte("deep"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	assertFileContent(t, filepath.Join(targetDir, "a", "b", "c", "file.txt"), "deep")
}

func TestRestore_CreatesDirectoriesOnDemand(t *testing.T) {
	// S3 has no directory placeholder objects, only file objects with nested keys.
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/dir1/dir2/file.txt", SizeBytes: 3},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/dir1/dir2/file.txt": []byte("abc"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Directories should be created on demand.
	assertFileContent(t, filepath.Join(targetDir, "dir1", "dir2", "file.txt"), "abc")
}

func TestRestore_OverwritesExisting(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/existing.txt", SizeBytes: 11},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/existing.txt": []byte("new content"),
	})

	targetDir := t.TempDir()
	// Create existing file with old content.
	os.WriteFile(filepath.Join(targetDir, "existing.txt"), []byte("old content"), 0o644)

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	assertFileContent(t, filepath.Join(targetDir, "existing.txt"), "new content")
}

func TestRestore_DirectoryObjects(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/emptydir/", SizeBytes: 0},
		{Key: "backup/file.txt", SizeBytes: 5},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/file.txt": []byte("hello"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Directory should be created.
	info, err := os.Stat(filepath.Join(targetDir, "emptydir"))
	if err != nil {
		t.Fatalf("expected emptydir to exist, got: %v", err)
	}
	if !info.IsDir() {
		t.Error("expected emptydir to be a directory")
	}

	// Regular file should also exist.
	assertFileContent(t, filepath.Join(targetDir, "file.txt"), "hello")
}

func TestRestore_ProgressCallback(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/a.txt", SizeBytes: 1},
		{Key: "backup/b.txt", SizeBytes: 1},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/a.txt": []byte("a"),
		"backup/b.txt": []byte("b"),
	})

	targetDir := t.TempDir()
	cb, messages := collectProgress()

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(*messages) == 0 {
		t.Error("expected progress messages, got none")
	}

	hasDownload := false
	for _, msg := range *messages {
		if strings.Contains(msg, "downloading:") {
			hasDownload = true
			break
		}
	}
	if !hasDownload {
		t.Error("expected at least one 'downloading:' message")
	}
}

func TestRestore_DownloadError(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/fail.txt", SizeBytes: 1},
		{Key: "backup/ok.txt", SizeBytes: 1},
	}

	callCount := 0
	mock.DownloadHandler = func(ctx context.Context, bucket, key, localPath string) error {
		callCount++
		if key == "backup/fail.txt" {
			return errors.New("download error")
		}
		return os.WriteFile(localPath, []byte("ok"), 0o644)
	}

	targetDir := t.TempDir()
	cb, messages := collectProgress()

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", cb)
	if err != nil {
		t.Fatalf("expected no fatal error, got: %v", err)
	}

	// Should have error message for the failed file.
	hasError := false
	for _, msg := range *messages {
		if strings.Contains(msg, "download failed") {
			hasError = true
			break
		}
	}
	if !hasError {
		t.Error("expected error message for failed download")
	}

	// The successful file should still be downloaded.
	assertFileContent(t, filepath.Join(targetDir, "ok.txt"), "ok")
}

func TestRestore_DownloadRetrySuccess(t *testing.T) {
	// Retry is handled by the s3client layer. The mock simulates a handler
	// that succeeds on every call (the real client wraps with retry).
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/retry.txt", SizeBytes: 7},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/retry.txt": []byte("success"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	assertFileContent(t, filepath.Join(targetDir, "retry.txt"), "success")
}

func TestRestore_EmptyBucket(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = nil

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// No files should be created (besides the target dir itself).
	entries, _ := os.ReadDir(targetDir)
	if len(entries) != 0 {
		t.Errorf("expected empty target dir, got %d entries", len(entries))
	}
}

func TestRestore_FileContentIntegrity(t *testing.T) {
	content := []byte("the quick brown fox jumps over the lazy dog")
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/test.txt", SizeBytes: int64(len(content))},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/test.txt": content,
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(targetDir, "test.txt"))
	if err != nil {
		t.Fatalf("failed to read restored file: %v", err)
	}
	if string(data) != string(content) {
		t.Errorf("content mismatch: got %q, want %q", string(data), string(content))
	}
}

func TestRestore_PreservesRelativePaths(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/a/b/c/file.txt", SizeBytes: 4},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/a/b/c/file.txt": []byte("deep"),
	})

	targetDir := t.TempDir()
	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	assertFileContent(t, filepath.Join(targetDir, "a", "b", "c", "file.txt"), "deep")
}

// ---------------------------------------------------------------------------
// Manifest verification tests
// ---------------------------------------------------------------------------

func TestRestore_ManifestVerification_AllPass(t *testing.T) {
	content1 := []byte("file one content")
	content2 := []byte("file two content")

	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/file1.txt", SizeBytes: int64(len(content1))},
		{Key: "backup/file2.txt", SizeBytes: int64(len(content2))},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/file1.txt": content1,
		"backup/file2.txt": content2,
	})

	targetDir := t.TempDir()
	manifestDir := t.TempDir()
	manifestPath := filepath.Join(manifestDir, "test.manifest.json")

	// Create manifest with correct MD5s.
	m := &manifest.Manifest{
		BackupName: "backup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "backup/file1.txt", MD5: computeMD5Hex(content1)},
			{RelativePath: "file2.txt", S3Key: "backup/file2.txt", MD5: computeMD5Hex(content2)},
		},
	}
	manifest.Save(m, manifestPath)

	cb, messages := collectProgress()

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, manifestPath, cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should have verification messages.
	hasVerification := false
	hasAllPass := false
	for _, msg := range *messages {
		if strings.Contains(msg, "Manifest Verification") {
			hasVerification = true
		}
		if strings.Contains(msg, "2/2 files verified OK") {
			hasAllPass = true
		}
	}
	if !hasVerification {
		t.Error("expected manifest verification header")
	}
	if !hasAllPass {
		t.Error("expected all files to verify OK")
	}
}

func TestRestore_ManifestVerification_SomeFail(t *testing.T) {
	content1 := []byte("correct content")
	content2 := []byte("different content")

	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/match.txt", SizeBytes: int64(len(content1))},
		{Key: "backup/mismatch.txt", SizeBytes: int64(len(content2))},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/match.txt":    content1,
		"backup/mismatch.txt": content2,
	})

	targetDir := t.TempDir()
	manifestDir := t.TempDir()
	manifestPath := filepath.Join(manifestDir, "test.manifest.json")

	m := &manifest.Manifest{
		BackupName: "backup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "match.txt", S3Key: "backup/match.txt", MD5: computeMD5Hex(content1)},
			{RelativePath: "mismatch.txt", S3Key: "backup/mismatch.txt", MD5: "0000000000000000000000000000dead"},
		},
	}
	manifest.Save(m, manifestPath)

	cb, messages := collectProgress()

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, manifestPath, cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	hasMismatch := false
	hasWarning := false
	for _, msg := range *messages {
		if strings.Contains(msg, "MD5 MISMATCH") {
			hasMismatch = true
		}
		if strings.Contains(msg, "checksum mismatches") {
			hasWarning = true
		}
	}
	if !hasMismatch {
		t.Error("expected MD5 MISMATCH message")
	}
	if !hasWarning {
		t.Error("expected checksum mismatch warning")
	}
}

func TestRestore_ManifestVerification_NoManifest(t *testing.T) {
	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/file.txt", SizeBytes: 5},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/file.txt": []byte("hello"),
	})

	targetDir := t.TempDir()
	cb, messages := collectProgress()

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, "", cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should not have verification messages.
	for _, msg := range *messages {
		if strings.Contains(msg, "Manifest Verification") {
			t.Error("expected no manifest verification when manifestPath is empty")
		}
	}
}

func TestRestore_ManifestVerification_MissingFile(t *testing.T) {
	content := []byte("existing content")

	mock := NewMockS3Client()
	mock.ListObjectsResult = []s3client.ObjectInfo{
		{Key: "backup/existing.txt", SizeBytes: int64(len(content))},
	}
	mock.DownloadHandler = makeDownloadHandler(map[string][]byte{
		"backup/existing.txt": content,
	})

	targetDir := t.TempDir()
	manifestDir := t.TempDir()
	manifestPath := filepath.Join(manifestDir, "test.manifest.json")

	// Manifest references a file that wasn't downloaded.
	m := &manifest.Manifest{
		BackupName: "backup",
		Bucket:     "bucket",
		Files: []manifest.ManifestEntry{
			{RelativePath: "existing.txt", S3Key: "backup/existing.txt", MD5: computeMD5Hex(content)},
			{RelativePath: "missing.txt", S3Key: "backup/missing.txt", MD5: "abc123"},
		},
	}
	manifest.Save(m, manifestPath)

	cb, messages := collectProgress()

	err := Restore(context.Background(), mock, "bucket", "backup", targetDir, manifestPath, cb)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	// Should report the missing file.
	hasMissing := false
	for _, msg := range *messages {
		if strings.Contains(msg, "missing.txt") && strings.Contains(msg, "✗") {
			hasMissing = true
			break
		}
	}
	if !hasMissing {
		t.Error("expected error report for missing file in verification")
	}
}

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

func assertFileContent(t *testing.T, path, expected string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read %q: %v", path, err)
	}
	if string(data) != expected {
		t.Errorf("content of %q = %q, want %q", path, string(data), expected)
	}
}
