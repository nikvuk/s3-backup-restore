package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// ComputeMD5 tests
// ---------------------------------------------------------------------------

func TestComputeMD5_KnownContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known.txt")
	if err := os.WriteFile(path, []byte("hello world"), 0o644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	got, err := ComputeMD5(path)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	// MD5 of "hello world" = 5eb63bbbe01eeed093cb22bb8f5acdc3
	want := "5eb63bbbe01eeed093cb22bb8f5acdc3"
	if got != want {
		t.Errorf("ComputeMD5 = %q, want %q", got, want)
	}
}

func TestComputeMD5_EmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(path, []byte{}, 0o644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	got, err := ComputeMD5(path)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	// MD5 of empty input
	want := "d41d8cd98f00b204e9800998ecf8427e"
	if got != want {
		t.Errorf("ComputeMD5 = %q, want %q", got, want)
	}
}

func TestComputeMD5_FileNotFound(t *testing.T) {
	_, err := ComputeMD5("/nonexistent/path/file.txt")
	if err == nil {
		t.Fatal("expected error for non-existent file, got nil")
	}
}

func TestComputeMD5_LargeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large.bin")

	// Create a file larger than typical read buffers (1 MB)
	data := make([]byte, 1024*1024)
	for i := range data {
		data[i] = byte(i % 256)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	got, err := ComputeMD5(path)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got == "" {
		t.Error("expected non-empty MD5 digest")
	}
	if len(got) != 32 {
		t.Errorf("expected 32-char hex digest, got %d chars: %q", len(got), got)
	}
}

// ---------------------------------------------------------------------------
// Generate tests
// ---------------------------------------------------------------------------

func TestGenerate_MultipleFiles(t *testing.T) {
	files := []FileInfo{
		{RelativePath: "file1.txt", S3Key: "backup/file1.txt", MD5: "abc123", SizeBytes: 100},
		{RelativePath: "subdir/file2.txt", S3Key: "backup/subdir/file2.txt", MD5: "def456", SizeBytes: 200},
	}

	m := Generate("backup", "test-bucket", files)

	if m.BackupName != "backup" {
		t.Errorf("BackupName = %q, want %q", m.BackupName, "backup")
	}
	if m.Bucket != "test-bucket" {
		t.Errorf("Bucket = %q, want %q", m.Bucket, "test-bucket")
	}
	if len(m.Files) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(m.Files))
	}
	if m.Files[0].MD5 != "abc123" {
		t.Errorf("Files[0].MD5 = %q, want %q", m.Files[0].MD5, "abc123")
	}
	if m.Files[1].RelativePath != "subdir/file2.txt" {
		t.Errorf("Files[1].RelativePath = %q, want %q", m.Files[1].RelativePath, "subdir/file2.txt")
	}
}

func TestGenerate_WithBackupName(t *testing.T) {
	files := []FileInfo{
		{RelativePath: "doc.txt", S3Key: "myproject/doc.txt", MD5: "aaa", SizeBytes: 50},
	}

	m := Generate("myproject", "bucket", files)

	if m.BackupName != "myproject" {
		t.Errorf("BackupName = %q, want %q", m.BackupName, "myproject")
	}
	if m.Files[0].S3Key != "myproject/doc.txt" {
		t.Errorf("S3Key = %q, want %q", m.Files[0].S3Key, "myproject/doc.txt")
	}
}

func TestGenerate_EmptyDirectory(t *testing.T) {
	m := Generate("backup", "bucket", nil)

	if len(m.Files) != 0 {
		t.Errorf("expected 0 entries for empty dir, got %d", len(m.Files))
	}
}

// ---------------------------------------------------------------------------
// GenerateFromDir tests
// ---------------------------------------------------------------------------

func TestGenerateFromDir_MultipleFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("aaa"), 0o644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "b.txt"), []byte("bbb"), 0o644)

	m, err := GenerateFromDir("proj", "bucket", dir)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if len(m.Files) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(m.Files))
	}
	// Verify S3 keys include backup name
	for _, entry := range m.Files {
		if !strings.HasPrefix(entry.S3Key, "proj/") {
			t.Errorf("S3Key %q should start with 'proj/'", entry.S3Key)
		}
		if entry.MD5 == "" {
			t.Errorf("MD5 should be populated for %q", entry.RelativePath)
		}
	}
}

// ---------------------------------------------------------------------------
// Save / Load tests
// ---------------------------------------------------------------------------

func TestSave_WritesJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.manifest.json")

	m := &Manifest{
		BackupName: "backup",
		Bucket:     "bucket",
		Files: []ManifestEntry{
			{RelativePath: "file.txt", S3Key: "backup/file.txt", MD5: "abc", SizeBytes: 10},
		},
	}

	if err := Save(m, path); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read saved manifest: %v", err)
	}

	// Verify it's valid JSON
	var parsed map[string]interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("saved manifest is not valid JSON: %v", err)
	}

	if parsed["backup_name"] != "backup" {
		t.Errorf("backup_name = %v, want %q", parsed["backup_name"], "backup")
	}
}

func TestSave_CreatesParentDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deep", "nested", "dir", "test.manifest.json")

	m := &Manifest{
		BackupName: "backup",
		Bucket:     "bucket",
		Files:      []ManifestEntry{},
	}

	if err := Save(m, path); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Fatal("expected manifest file to exist after Save")
	}
}

func TestLoad_ValidManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.manifest.json")

	original := &Manifest{
		BackupName: "mybackup",
		Bucket:     "mybucket",
		Files: []ManifestEntry{
			{RelativePath: "file1.txt", S3Key: "mybackup/file1.txt", MD5: "abc123", SizeBytes: 100},
			{RelativePath: "sub/file2.txt", S3Key: "mybackup/sub/file2.txt", MD5: "def456", SizeBytes: 200},
		},
	}

	if err := Save(original, path); err != nil {
		t.Fatalf("failed to save manifest: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if loaded.BackupName != original.BackupName {
		t.Errorf("BackupName = %q, want %q", loaded.BackupName, original.BackupName)
	}
	if loaded.Bucket != original.Bucket {
		t.Errorf("Bucket = %q, want %q", loaded.Bucket, original.Bucket)
	}
	if len(loaded.Files) != len(original.Files) {
		t.Fatalf("file count = %d, want %d", len(loaded.Files), len(original.Files))
	}
	for i, entry := range loaded.Files {
		if entry.RelativePath != original.Files[i].RelativePath {
			t.Errorf("Files[%d].RelativePath = %q, want %q", i, entry.RelativePath, original.Files[i].RelativePath)
		}
		if entry.MD5 != original.Files[i].MD5 {
			t.Errorf("Files[%d].MD5 = %q, want %q", i, entry.MD5, original.Files[i].MD5)
		}
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := Load("/nonexistent/manifest.json")
	if err == nil {
		t.Fatal("expected error for non-existent file, got nil")
	}
}

func TestLoad_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	os.WriteFile(path, []byte("this is not json {{{"), 0o644)

	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error for invalid JSON, got nil")
	}
}

// ---------------------------------------------------------------------------
// Verify tests
// ---------------------------------------------------------------------------

func TestVerify_AllMatch(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("world"), 0o644)

	md5A, _ := ComputeMD5(filepath.Join(dir, "a.txt"))
	md5B, _ := ComputeMD5(filepath.Join(dir, "b.txt"))

	m := &Manifest{
		Files: []ManifestEntry{
			{RelativePath: "a.txt", MD5: md5A},
			{RelativePath: "b.txt", MD5: md5B},
		},
	}

	results := Verify(m, dir)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	for _, r := range results {
		if !r.Match {
			t.Errorf("expected match for %q, got mismatch (expected=%q, actual=%q)", r.RelativePath, r.ExpectedMD5, r.ActualMD5)
		}
		if r.Error != nil {
			t.Errorf("unexpected error for %q: %v", r.RelativePath, r.Error)
		}
	}
}

func TestVerify_SomeMismatch(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "match.txt"), []byte("correct"), 0o644)
	os.WriteFile(filepath.Join(dir, "mismatch.txt"), []byte("different content"), 0o644)

	md5Match, _ := ComputeMD5(filepath.Join(dir, "match.txt"))

	m := &Manifest{
		Files: []ManifestEntry{
			{RelativePath: "match.txt", MD5: md5Match},
			{RelativePath: "mismatch.txt", MD5: "0000000000000000000000000000dead"},
		},
	}

	results := Verify(m, dir)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if !results[0].Match {
		t.Error("expected match for match.txt")
	}
	if results[1].Match {
		t.Error("expected mismatch for mismatch.txt")
	}
}

func TestVerify_MissingLocalFile(t *testing.T) {
	dir := t.TempDir()

	m := &Manifest{
		Files: []ManifestEntry{
			{RelativePath: "nonexistent.txt", MD5: "abc123"},
		},
	}

	results := Verify(m, dir)
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Match {
		t.Error("expected no match for missing file")
	}
	if results[0].Error == nil {
		t.Error("expected error for missing file")
	}
}

// ---------------------------------------------------------------------------
// DefaultFileName tests
// ---------------------------------------------------------------------------

func TestDefaultFileName_Simple(t *testing.T) {
	got := DefaultFileName("myproject")
	want := "myproject.manifest.json"
	if got != want {
		t.Errorf("DefaultFileName(%q) = %q, want %q", "myproject", got, want)
	}
}
