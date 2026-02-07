# S3 Backup & Restore — Architecture Plan

## Overview

A terminal UI application built in Go using the **tview** library that allows users to:
- **Back up** files and directories from a local source directory to an S3-compatible bucket
- **Restore** a complete backup from an S3 bucket to a local target directory

The application supports any S3-compatible provider via path-style addressing.

---

## Project Structure

```
s3-backup-restore/
├── main.go                          # Entry point, CLI flag parsing, app bootstrap
├── go.mod
├── go.sum
├── s3-backup-restore.cfg.example    # Example configuration file
├── plans/
│   └── plan.md                      # This file
├── testdata/                        # Test fixtures
│   ├── valid.toml                   # Valid config for testing
│   ├── missing_fields.toml          # Config with missing required fields
│   ├── invalid.toml                 # Malformed TOML
│   └── sample_tree/                 # Sample directory tree for backup tests
│       ├── file1.txt
│       ├── subdir/
│       │   └── file2.txt
│       └── empty_dir/
└── internal/
    ├── config/
    │   ├── config.go                # TOML config file loading and validation
    │   └── config_test.go           # Config unit tests
    ├── s3client/
    │   ├── client.go                # S3 client setup with path-style addressing, retry logic
    │   ├── interface.go             # S3Client interface for mocking
    │   ├── retry.go                 # Retry wrapper: 3 retries with 10s delay
    │   └── client_test.go           # S3 client unit tests
    ├── manifest/
    │   ├── manifest.go              # Manifest file creation, loading, and MD5 verification
    │   └── manifest_test.go         # Manifest unit tests
    ├── backup/
    │   ├── backup.go                # Backup logic: walk dirs, upload to S3, generate manifest
    │   └── backup_test.go           # Backup unit tests
    ├── restore/
    │   ├── restore.go               # Restore logic: list S3 objects, download, verify manifest
    │   └── restore_test.go          # Restore unit tests
    └── ui/
        ├── app.go                   # Main TUI app, page routing, layout
        ├── backup_view.go           # Backup screen: dir input, file tree, manifest path, progress
        ├── restore_view.go          # Restore screen: dir input, manifest path, progress
        └── progress.go              # Reusable progress bar component
```

---

## Configuration File

**Format:** TOML  
**Default location:** `$HOME/s3-backup-restore.cfg`  
**CLI override:** `-config /path/to/config.cfg` or `-c /path/to/config.cfg`

### Example `s3-backup-restore.cfg`

```toml
[s3]
endpoint    = "https://s3.amazonaws.com"
bucket      = "my-backup-bucket"
region      = "us-east-1"
backup_name = "myproject"   # Required: plain name used as the top-level S3 key prefix for this backup

[credentials]
access_key = "AKIAIOSFODNN7EXAMPLE"
secret_key = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
```

### Config Struct

```go
type Config struct {
    S3          S3Config          `toml:"s3"`
    Credentials CredentialsConfig `toml:"credentials"`
}

type S3Config struct {
    Endpoint   string `toml:"endpoint"`
    Bucket     string `toml:"bucket"`
    Region     string `toml:"region"`
    BackupName string `toml:"backup_name"` // Required: plain name (no slashes), e.g. "myproject"
}

type CredentialsConfig struct {
    AccessKey string `toml:"access_key"`
    SecretKey string `toml:"secret_key"`
}
```

> **BackupName behavior:** `backup_name` is a **required**, plain string identifier (no slashes allowed) that acts as the top-level S3 key prefix for all objects in this backup. All S3 keys are stored under `<backup_name>/<relative-path>`. For example, with `backup_name = "myproject"` and a local file `docs/readme.md`, the S3 key becomes `myproject/docs/readme.md`. During restore, only objects under the backup name are listed, and the backup name is stripped when writing to the local target directory.

---

## Dependencies

| Package | Purpose |
|---------|---------|
| `github.com/rivo/tview` | Terminal UI framework |
| `github.com/pelletier/go-toml` | TOML config file parsing |
| `github.com/aws/aws-sdk-go-v2` | AWS SDK core |
| `github.com/aws/aws-sdk-go-v2/config` | AWS SDK configuration |
| `github.com/aws/aws-sdk-go-v2/service/s3` | S3 service client |
| `github.com/aws/aws-sdk-go-v2/credentials` | Static credential provider |

---

## Component Design

### 1. `main.go` — Entry Point

- Parse CLI flags using Go standard `flag` package:
  - `-config` / `-c`: path to TOML config file
- If no flag provided, default to `$HOME/s3-backup-restore.cfg`
- Load and validate the config
- Initialize the S3 client
- Launch the TUI application

### 2. `internal/config/config.go` — Configuration

- `Load(path string) (*Config, error)` — reads and parses the TOML file
- `Validate(cfg *Config) error` — ensures all required fields are populated
- Returns descriptive errors for missing or invalid fields

### 3. `internal/s3client/client.go` — S3 Client

- Creates an AWS SDK v2 S3 client with:
  - **Static credentials** from config
  - **Custom endpoint** from config
  - **Path-style addressing** enabled via `UsePathStyle: true`
  - **Region** from config
- Exposes methods:
  - `UploadFile(ctx, bucket, key, localPath) (string, error)` — opens the file, streams its content to S3 via `PutObject`, and simultaneously computes the MD5 hex digest using `io.TeeReader` (single-pass I/O). Each retry re-opens the file from the beginning, so the returned MD5 always corresponds to the full, successfully uploaded content.
  - `DownloadFile(ctx, bucket, key, localPath) error`
  - `ListObjects(ctx, bucket, prefix) ([]ObjectInfo, error)` — calls `ListObjectsV2` **without a delimiter** so all objects under the prefix are returned as a flat list (no common-prefix grouping). **Handles pagination**: if the response is truncated (`IsTruncated`), continues fetching with the `ContinuationToken` until all objects are retrieved.
  - `DeleteObject(ctx, bucket, key) error`
  - `DeleteAllWithPrefix(ctx, bucket, prefix) error` — deletes all objects under a given prefix (used to clear existing backup before overwriting)

### 3a. `internal/s3client/retry.go` — Retry Logic

- **Retry wrapper** for upload and download operations
- On initial error, retries up to **3 times** with a **10-second delay** between each retry
- Applies to `UploadFile` and `DownloadFile` only (not to list/delete operations)
- Logs each retry attempt (retry number, error, file being retried) via the progress callback
- After all retries exhausted, returns the last error

```go
const maxRetries = 3
const retryDelay = 10 * time.Second

func withRetry(ctx context.Context, operation func() error) error {
    var lastErr error
    for attempt := 0; attempt <= maxRetries; attempt++ {
        lastErr = operation()
        if lastErr == nil {
            return nil
        }
        if attempt < maxRetries {
            select {
            case <-ctx.Done():
                return ctx.Err()
            case <-time.After(retryDelay):
            }
        }
    }
    return fmt.Errorf("operation failed after %d retries: %w", maxRetries, lastErr)
}
```

### 3b. `internal/manifest/manifest.go` — Backup Manifest

The manifest file records every file in a backup along with its MD5 checksum for integrity verification on restore.

**Manifest file naming:** `<backup_name>.manifest.json` (e.g., `myproject.manifest.json`)

**Manifest file location:**
- **On backup:** The user is asked in the TUI where to store the manifest file (local directory path)
- **On restore:** The user is asked in the TUI where to retrieve the manifest file from (local file path)

**Format:** JSON

```go
type Manifest struct {
    BackupName string            `json:"backup_name"`
    Bucket     string            `json:"bucket"`
    CreatedAt  time.Time         `json:"created_at"`
    Files      []ManifestEntry   `json:"files"`
}

type ManifestEntry struct {
    RelativePath string `json:"relative_path"`
    S3Key        string `json:"s3_key"`
    MD5          string `json:"md5"`
    SizeBytes    int64  `json:"size_bytes"`
}
```

**Functions:**

- `ComputeMD5(filePath string) (string, error)` — computes MD5 hex digest of a local file by streaming from disk (does not load entire file into memory)
- `Generate(backupName, bucket, sourceDir string, files []FileInfo) (*Manifest, error)` — walks backed-up files, computes MD5 for each, builds the manifest
- `Save(manifest *Manifest, outputPath string) error` — writes the manifest to a JSON file
- `Load(manifestPath string) (*Manifest, error)` — reads a manifest JSON file
- `Verify(manifest *Manifest, targetDir string) ([]VerificationResult, error)` — for each entry, computes MD5 of the restored local file and compares with manifest; returns a list of results indicating pass/fail per file
- `DefaultFileName(backupName string) string` — generates the default manifest filename from the backup name (e.g. `"myproject"` → `"myproject.manifest.json"`)

### 4. `internal/backup/backup.go` — Backup Logic

- `CheckExistingBackup(ctx, client, bucket, backupName) (bool, int, error)` — checks if objects already exist under the backup name; returns whether they exist and the count
- `ClearBackup(ctx, client, bucket, backupName, progressCb) error` — deletes all existing objects under the backup name before uploading
- `Backup(ctx, client, bucket, backupName, sourceDir, selectedPaths, manifestPath, incremental, existingManifest, progressCb) error`
- **Pre-backup flow:**
  1. Check if objects already exist under the S3 backup name via `CheckExistingBackup`
  2. If objects exist, return this information to the UI so it can show a **three-option dialog**:
     - **"Incremental"** — keep existing objects and only upload new or modified files
     - **"Full (overwrite)"** — delete all existing objects and upload everything fresh
     - **"Cancel"** — abort the backup
  3. If the user chooses **Full**: call `ClearBackup` to delete all existing objects, then proceed with a full upload
  4. If the user chooses **Incremental**: load the existing manifest file (the user must provide its path); then:
     - **Diff phase** (before any uploads): walk all selected local files and compute each file's MD5. Compare against the manifest to build three lists:
       - **Upload list** — files not in the manifest (new) or with a different MD5 (modified)
       - **Skip list** — files in the manifest with a matching MD5 (unchanged)
       - **Delete list** — manifest entries whose `RelativePath` no longer exists locally (deleted files)
     - **Delete phase**: for each entry in the delete list, call `DeleteObject` to remove the corresponding S3 object
     - **Upload phase**: upload only the files in the upload list. Progress total = len(upload list), excluding skipped and deleted files
     - **Directory placeholders**: if a new file's parent directory does not already have a placeholder object in S3, create one (zero-byte object with trailing `/`). Directory placeholders do **not** count toward progress.
     - **Manifest update**: remove deleted entries, add new entries, update modified entries, keep unchanged entries. Save the updated manifest.
  5. If the user chooses **Cancel**: abort the backup
- Walks the source directory recursively using `filepath.WalkDir`
- If `selectedPaths` is nil/empty, backs up everything; otherwise filters to selected entries
- **First pass (full mode):** count total **files** to upload, excluding directories (for progress tracking)
- **First pass (incremental mode):** the diff phase (described above) produces the upload list; progress total = len(upload list). Unchanged files and deleted files are excluded from the progress total.
- For each file to upload:
  - Computes the S3 key as `<backup_name>/<relative-path>`
  - Uploads via `s3client.UploadFile` (with retry: 3 attempts, 10s delay); each retry re-opens the file from the beginning and streams it to S3 while computing the MD5 checksum in a single pass (using `io.TeeReader` to feed both the HTTP body and an `md5.Hash` simultaneously). The returned MD5 hex digest always corresponds to the successfully uploaded content.
  - Records the returned MD5 for the manifest
  - Calls `progressCb` with current file name and file-count progress (e.g. `"3/17 — uploading: docs/readme.md"`); the total (17) counts only files that need uploading
- Empty directories are represented by a zero-byte object with a trailing `/` key. In incremental mode, directory placeholders are created for new subdirectories but do **not** count toward progress.
- **Post-backup (full mode):** generates and saves the manifest file to the user-specified `manifestPath` containing all backed-up file paths and their MD5 checksums.
- **Post-backup (incremental mode):** updates the manifest by removing entries for locally deleted files, adding entries for new files, updating entries for modified files, and keeping entries for unchanged files. Saves the updated manifest to the user-specified `manifestPath`.

### 5. `internal/restore/restore.go` — Restore Logic

- `Restore(ctx, client, bucket, backupName, targetDir, manifestPath, progressCb) error`
- Lists all objects in the bucket **under the backup name** using `s3client.ListObjects(ctx, bucket, backupName)` — this calls `ListObjectsV2` **without a delimiter**, handling pagination automatically, returning a flat list of all object keys (including zero-byte directory placeholders)
- Counts total **non-directory** objects (keys not ending with `/`) for progress tracking
- For each object:
  - Strips the backup name from the S3 key to derive the local relative path
  - **Always** creates parent directories via `os.MkdirAll` before writing — this ensures directories are created on demand regardless of whether a zero-byte directory placeholder object exists in S3
  - If the key ends with `/` (directory placeholder): creates the directory only, does not attempt to download content, does **not** increment the progress counter
  - Otherwise: downloads the object to the corresponding local path (with retry: 3 attempts, 10s delay), overwriting existing files; increments the progress counter
  - Calls `progressCb` with current file name and file-count progress (e.g. `"7/20 — downloading: images/photo2.png"`); the total (20) counts only non-directory objects
- **Post-restore manifest verification:**
  - If `manifestPath` is provided, loads the manifest file
  - For each entry in the manifest, computes MD5 of the restored local file
  - Compares with the MD5 in the manifest
  - Reports verification results in the status log: ✓ for matching, ✗ for mismatches
  - Shows a summary: "N/M files verified successfully, X files with checksum mismatches"

### 6. `internal/ui/` — Terminal UI

#### `app.go` — Main Application

- Creates a `tview.Application`
- Sets up a `tview.Pages` container for navigation between views
- Registers pages: Main Menu, Backup View, Restore View
- Handles global key bindings, such as Escape for going back to main menu and Ctrl-Q for quitting

#### Main Menu Layout

- A centered list with three options:
  1. **Backup** — navigates to backup view
  2. **Restore** — navigates to restore view
  3. **Quit** — exits the application

#### `backup_view.go` — Backup View

- **Source directory input** — `tview.InputField` for the user to specify the source directory path
- **Load button** — populates the file tree after specifying the source directory
- **File tree** — `tview.TreeView` showing the directory structure of the source path
  - Each node has a reference with a selected/unselected state
  - Toggling a directory toggles all its children
  - By default all entries are selected
- **Manifest save path** — `tview.InputField` for specifying where to save the manifest file (local directory path); defaults to the source directory with the auto-generated manifest filename (e.g. `myproject.manifest.json`)
- **Start Backup button** — triggers the backup operation with selected files
  - Before starting, checks if a backup already exists under the configured backup name
  - If existing objects are found, shows a **three-option modal**: *"A backup already exists under 'myproject' with N objects."*
    - **"Incremental"** — only upload new or modified files (compared against the existing manifest); the user must provide the manifest file path
    - **"Full overwrite"** — delete all existing objects and upload everything fresh
    - **"Cancel"** — return to backup view without changes
  - If no existing objects → proceeds directly with a full backup
- **Progress bar** — `tview.TextView` or custom gauge showing file-count progress (used for both deletion and upload phases)
- **Status log** — `tview.TextView` scrollable log of operations (includes retry attempts and manifest generation status)

#### `restore_view.go` — Restore View

- **Target directory input** — `tview.InputField` for the local restore destination
- **Manifest file path** — `tview.InputField` for specifying the manifest file to use for integrity verification (optional — if left empty, restore proceeds without verification)
- **Start Restore button** — triggers the restore operation
- **Progress bar** — shows download progress
- **Status log** — scrollable log of operations (includes retry attempts; after download, shows manifest verification results per file)

#### `progress.go` — Progress Component

- Reusable progress bar widget built with `tview.TextView`
- Progress is based on **file count** (files completed / total non-directory files)
- Directory placeholder objects are excluded from the total and do not advance the counter
- Shows: `[████████░░░░░░░░] 9/17 — uploading: docs/readme.md`
- Thread-safe updates via `tview.Application.QueueUpdateDraw`

---

## Application Flow

```mermaid
flowchart TD
    A[Start Application] --> B{Config flag provided?}
    B -->|Yes| C[Load config from specified path]
    B -->|No| D[Load config from HOME/s3-backup-restore.cfg]
    C --> E[Validate config]
    D --> E
    E -->|Invalid| F[Print error and exit]
    E -->|Valid| G[Initialize S3 client with path-style]
    G --> H[Launch TUI]
    H --> I[Main Menu]
    I -->|Backup| J[Backup View]
    I -->|Restore| K[Restore View]
    I -->|Quit| L[Exit]
    J --> J1[Enter source directory path]
    J1 --> J2[Load and display file tree]
    J2 --> J3[Select/deselect files and directories]
    J3 --> J4[Click Start Backup]
    J4 --> J5{Existing backup under backup name?}
    J5 -->|Yes| J5a[Show three-option dialog: Incremental / Full / Cancel]
    J5a -->|Full| J5b[Delete all objects under backup name]
    J5a -->|Incremental| J5c[Load existing manifest and diff files]
    J5a -->|Cancel| J[Backup View]
    J5b --> J6[Walk selected files and upload to S3 under backup name]
    J5c --> J6i[Upload only new/modified files]
    J6i --> J7[Show progress bar and status log]
    J5 -->|No| J6
    J6 --> J7[Show progress bar and status log]
    J7 --> I
    K --> K1[Enter target directory path]
    K1 --> K2[Click Start Restore]
    K2 --> K3[List S3 objects under configured backup name]
    K3 --> K4[Download each object to target directory]
    K4 --> K5[Show progress bar and status log]
    K5 --> I
```

---

## Backup Flow Detail

```mermaid
flowchart TD
    A[User specifies source directory] --> B[Load directory tree into tview.TreeView]
    B --> C[User selects/deselects nodes]
    C --> D[User clicks Start Backup]
    D --> E[Collect selected file paths]
    E --> P{Objects exist under S3 backup name?}
    P -->|Yes| Q[Show three-option dialog: Incremental / Full / Cancel]
    Q -->|Full| R[Delete all objects under backup name]
    Q -->|Incremental| T[Load existing manifest]
    Q -->|Cancel| S[Abort - return to backup view]
    R --> F{Selected paths empty?}
    T --> T1[Diff phase: walk selected files and compute MD5s]
    T1 --> T2{File in manifest with same MD5?}
    T2 -->|Yes| T3[Add to skip list - unchanged]
    T2 -->|No| T4[Add to upload list - new or modified]
    T3 --> T5{More files?}
    T4 --> T5
    T5 -->|Yes| T1
    T5 -->|No| T6[Find manifest entries not in local files - add to delete list]
    T6 --> T7[Delete S3 objects for deleted files]
    T7 --> T8[Set progress total = upload list size]
    T8 --> K[Stream upload-list files to S3 via PutObject with retry - MD5 computed during upload]
    P -->|No| F
    F -->|Yes| G[Back up all files in source dir]
    F -->|No| H[Back up only selected files]
    G --> I[filepath.WalkDir on source dir]
    H --> I
    I --> J[For each file: compute S3 key as backup_name + relative path]
    J --> K
    K --> K1{Upload succeeded?}
    K1 -->|No| K2{Retries remaining?}
    K2 -->|Yes| K3[Wait 10s then retry]
    K3 --> K
    K2 -->|No| K4[Log failure and continue]
    K1 -->|Yes| K5[Record MD5 from upload for manifest]
    K4 --> L[Update progress: N/M files]
    K5 --> L
    L --> M{More files?}
    M -->|Yes| J
    M -->|No| N[Generate or update manifest - remove deleted entries - add/update uploaded entries - keep unchanged]
    N --> O[Save manifest to user-specified path]
    O --> Summary[Backup complete - show summary]
```

---

## Restore Flow Detail

```mermaid
flowchart TD
    A[User specifies target directory] --> A1[User optionally specifies manifest path]
    A1 --> B[User clicks Start Restore]
    B --> C[ListObjectsV2 on bucket under backup name - no delimiter - paginated]
    C --> D[Calculate total non-directory files for progress]
    D --> E[For each S3 object]
    E --> F[Strip backup name from key and derive local path]
    F --> G[Create parent directories via MkdirAll - always]
    G --> H{Key ends with a slash?}
    H -->|Yes| I[Create directory only - placeholder object]
    H -->|No| J[Download object via GetObject with retry]
    J --> J1{Download succeeded?}
    J1 -->|No| J2{Retries remaining?}
    J2 -->|Yes| J3[Wait 10s then retry]
    J3 --> J
    J2 -->|No| J4[Log failure and continue]
    J1 -->|Yes| K[Write to local file - overwrite if exists]
    I --> L[Skip progress increment - directory placeholder]
    J4 --> L
    K --> L
    L --> M{More objects?}
    M -->|Yes| E
    M -->|No| V{Manifest file provided?}
    V -->|Yes| V1[Load manifest file]
    V1 --> V2[For each manifest entry: compute MD5 of restored file]
    V2 --> V3[Compare with manifest MD5]
    V3 --> V4[Report pass/fail per file in status log]
    V4 --> N[Restore complete - show summary with verification results]
    V -->|No| N
```

---

## TUI Layout Wireframes

### Main Menu

```
┌─────────────────────────────────────────┐
│          S3 Backup & Restore            │
│                                         │
│         > Backup                        │
│           Restore                       │
│           Quit                          │
│                                         │
│   [Ctrl+Q: Quit]                        │
└─────────────────────────────────────────┘
```

### Backup View

```
┌──────────────────────────────────────────────┐
│  BACKUP TO S3                                │
│                                              │
│  Source Dir:    [/home/user/data__________]   │
│  [Load]                                      │
│                                              │
│  ┌── File Selection ───────────────────────┐ │
│  │ [x] documents/                          │ │
│  │   [x] readme.md                         │ │
│  │   [x] notes.txt                         │ │
│  │ [x] images/                             │ │
│  │   [ ] photo1.png                        │ │
│  │   [x] photo2.png                        │ │
│  └─────────────────────────────────────────┘ │
│                                              │
│  Manifest Dir: [/home/user/data__________]   │
│  Manifest File: myproject.manifest.json      │
│                                              │
│  [Start Backup]  [Back to Menu]              │
│                                              │
│  [████████░░░░░░░░] 9/17 files              │
│  Uploading: documents/notes.txt              │
│                                              │
│  ┌── Status Log ───────────────────────────┐ │
│  │ ✓ documents/readme.md                   │ │
│  │ ⟳ documents/notes.txt retry 1/3...      │ │
│  │ ✓ documents/notes.txt                   │ │
│  └─────────────────────────────────────────┘ │
└──────────────────────────────────────────────┘
```

### Restore View

```
┌──────────────────────────────────────────────┐
│  RESTORE FROM S3                             │
│                                              │
│  Target Dir:    [/home/user/restore______]   │
│  Manifest File: [/home/user/data/backups-]   │
│                 (optional - for integrity     │
│                  verification)                │
│                                              │
│  [Start Restore]  [Back to Menu]             │
│                                              │
│  [██████████████░░] 20/23 files             │
│  Downloading: images/photo2.png              │
│                                              │
│  ┌── Status Log ───────────────────────────┐ │
│  │ ✓ documents/readme.md                   │ │
│  │ ✓ documents/notes.txt                   │ │
│  │ ⟳ images/photo1.png retry 2/3...        │ │
│  │ ✓ images/photo1.png                     │ │
│  │ ↓ images/photo2.png...                  │ │
│  │ ── Manifest Verification ──             │ │
│  │ ✓ documents/readme.md  MD5 OK           │ │
│  │ ✓ documents/notes.txt  MD5 OK           │ │
│  │ ✗ images/photo1.png    MD5 MISMATCH     │ │
│  │ ✓ images/photo2.png    MD5 OK           │ │
│  │ Summary: 3/4 files verified OK          │ │
│  └─────────────────────────────────────────┘ │
└──────────────────────────────────────────────┘
```

---

## S3 Client Configuration

The client must use **path-style addressing** to support S3-compatible providers:

```go
s3Client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
    o.BaseEndpoint = aws.String(cfg.S3.Endpoint)
    o.UsePathStyle = true
})
```

Static credentials are provided via:

```go
awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
    awsconfig.WithRegion(cfg.S3.Region),
    awsconfig.WithCredentialsProvider(
        credentials.NewStaticCredentialsProvider(
            cfg.Credentials.AccessKey,
            cfg.Credentials.SecretKey,
            "",
        ),
    ),
)
```

---

## Key Design Decisions

1. **Path-style S3 addressing** — enables compatibility with MinIO, Ceph, DigitalOcean Spaces, etc.
2. **No S3 versioning** — simple overwrite semantics for both backup and restore
3. **TOML config** — human-readable, well-supported in Go
4. **Backup-name–scoped S3 keys** — files are stored under a required `backup_name` (plain string, no slashes) with their relative path from the source directory, preserving directory structure
5a. **Incremental backup** — when a backup already exists, the user can choose incremental mode. The existing manifest is loaded and a diff phase compares each local file's MD5 against the manifest. Only new or modified files are uploaded; files that exist in the manifest but no longer exist locally are deleted from S3. The manifest is then updated: deleted entries removed, new entries added, modified entries updated, unchanged entries kept. Progress counts only files in the upload list, excluding skipped and deleted files. Directory placeholders are created for new subdirectories but do not count toward progress.
5. **Goroutine-safe TUI updates** — all progress updates go through `tview.Application.QueueUpdateDraw` to avoid race conditions
6. **Internal packages** — all packages under `internal/` to prevent external imports
7. **Progress callback pattern** — backup and restore functions accept a callback for progress reporting, keeping them decoupled from the UI
8. **Retry with backoff** — upload and download operations retry 3 times with 10-second delay on failure, improving resilience against transient network/S3 errors
9. **Manifest-based integrity** — each backup generates a JSON manifest with MD5 checksums per file; on restore, checksums are verified to detect corruption
10. **Streaming MD5 computation** — MD5 checksums are computed during the upload I/O pass using `io.TeeReader`, avoiding a separate read of the file and keeping memory usage constant regardless of file size. Each retry re-opens the file from the beginning, so the returned MD5 always corresponds to the successfully uploaded content.
11. **File-count progress** — progress is tracked as non-directory files completed vs total non-directory files (not bytes), keeping the implementation simple and the display accurate. Directory placeholder objects are excluded from the count.
12. **Directory-on-demand restore** — restore always creates parent directories via `MkdirAll` before writing each file, so it works correctly whether or not zero-byte directory placeholder objects exist in S3

---

## Error Handling Strategy

- **Config errors** — application exits with a descriptive message before TUI starts
- **S3 connection errors** — displayed as a modal dialog in the TUI
- **File permission errors** — logged in the status log, operation continues with remaining files
- **Individual file upload/download failures** — retried 3 times with 10-second delay; if all retries fail, logged in status log with error details, operation continues with remaining files
- **Manifest verification failures** — checksum mismatches are reported per file in the status log with a summary count; the restore is not rolled back but the user is clearly informed
- **Summary** — after backup/restore completes, show total files processed, failed count, retry count, and any error details

---

## Unit Test Plan

### Testing Strategy

- **Interface-based mocking**: The S3 client exposes an interface (`S3ClientAPI`) so backup and restore packages can be tested with a mock implementation — no real AWS calls needed
- **Test fixtures**: Static TOML files and directory trees under `testdata/` for config and backup tests
- **Table-driven tests**: Go idiomatic table-driven test pattern for all packages
- **Temporary directories**: Use `t.TempDir()` for tests that create/read files on disk
- **No TUI unit tests**: The `internal/ui/` package is difficult to unit test directly due to terminal rendering; it will be validated through manual testing and integration testing

### S3 Client Interface

The S3 client must expose an interface so other packages can accept a mock during testing:

```go
// internal/s3client/interface.go

type S3ClientAPI interface {
    UploadFile(ctx context.Context, bucket, key, localPath string) (string, error) // returns MD5 hex digest
    DownloadFile(ctx context.Context, bucket, key, localPath string) error
    ListObjects(ctx context.Context, bucket, prefix string) ([]ObjectInfo, error)
    DeleteObject(ctx context.Context, bucket, key string) error
    DeleteAllWithPrefix(ctx context.Context, bucket, prefix string) error
}
```

Backup and restore packages accept `S3ClientAPI` instead of the concrete client struct, enabling mock injection in tests.

---

### 1. `internal/config/config_test.go`

Test file location: `internal/config/config_test.go`
Test fixtures: `testdata/valid.toml`, `testdata/missing_fields.toml`, `testdata/invalid.toml`

| Test Name | Description | Expected Result |
|-----------|-------------|-----------------|
| `TestLoad_ValidConfig` | Load a valid TOML config with all fields populated | Returns `*Config` with correct values, no error |
| `TestLoad_ValidConfig_WithBackupName` | Load a valid config that includes a backup_name value | `S3.BackupName` is correctly populated |
| `TestLoad_FileNotFound` | Load from a non-existent path | Returns descriptive error mentioning file path |
| `TestLoad_MalformedTOML` | Load a file with invalid TOML syntax | Returns parse error |
| `TestValidate_AllFieldsPresent` | Validate a fully populated config | Returns nil |
| `TestValidate_MissingEndpoint` | Validate config with empty endpoint | Returns error mentioning "endpoint" |
| `TestValidate_MissingBucket` | Validate config with empty bucket | Returns error mentioning "bucket" |
| `TestValidate_MissingRegion` | Validate config with empty region | Returns error mentioning "region" |
| `TestValidate_MissingBackupName` | Validate config with empty backup_name | Returns error mentioning "backup_name" |
| `TestValidate_BackupNameWithSlashes` | Validate config where backup_name contains slashes | Returns error — slashes not allowed |
| `TestValidate_MissingAccessKey` | Validate config with empty access key | Returns error mentioning "access_key" |
| `TestValidate_MissingSecretKey` | Validate config with empty secret key | Returns error mentioning "secret_key" |

---

### 2. `internal/s3client/client_test.go`

Test file location: `internal/s3client/client_test.go`

These tests validate the client construction, configuration, and retry logic. Actual S3 operations are tested via integration tests or through the mock in backup/restore tests.

| Test Name | Description | Expected Result |
|-----------|-------------|-----------------|
| `TestNewClient_ValidConfig` | Create client with valid endpoint, region, credentials | Returns non-nil client, no error |
| `TestNewClient_PathStyleEnabled` | Verify client is configured with path-style addressing | Client options include `UsePathStyle: true` |
| `TestNewClient_CustomEndpoint` | Verify client uses the custom endpoint from config | Client endpoint matches configured value |
| `TestBuildS3Key_WithBackupName` | Test S3 key computation with a backup name | `"myproject/subdir/file.txt"` |
| `TestStripBackupName_WithBackupName` | Strip backup name from an S3 key | `"subdir/file.txt"` from `"myproject/subdir/file.txt"` |
| `TestUploadFile_ReturnsMD5` | Upload a file and verify MD5 hex digest is returned | Returned MD5 matches expected digest of file content |
| `TestWithRetry_SuccessOnFirstAttempt` | Operation succeeds immediately | Returns nil, operation called once |
| `TestWithRetry_SuccessOnSecondAttempt` | Operation fails once then succeeds | Returns nil, operation called twice |
| `TestWithRetry_SuccessOnThirdAttempt` | Operation fails twice then succeeds | Returns nil, operation called three times |
| `TestWithRetry_AllRetriesFail` | Operation fails on all 4 attempts | Returns error wrapping last error, operation called 4 times |
| `TestWithRetry_ContextCancelled` | Context is cancelled during retry delay | Returns context error, stops retrying |

---

### 3. `internal/backup/backup_test.go`

Test file location: `internal/backup/backup_test.go`
Uses: Mock `S3ClientAPI`, `t.TempDir()` for source directories

| Test Name | Description | Expected Result |
|-----------|-------------|-----------------|
| `TestBackup_AllFiles` | Backup entire source directory with no selection filter | All files uploaded to S3 with correct keys |
| `TestBackup_SelectedFiles` | Backup only selected files from the source directory | Only selected files uploaded |
| `TestBackup_WithBackupName` | Backup files with a configured backup name | S3 keys are `backupName/relative-path` |
| `TestBackup_EmptyDirectory` | Backup a source dir that contains an empty subdirectory | Empty dir represented as zero-byte object with trailing `/` |
| `TestBackup_NestedDirectories` | Backup deeply nested directory structure | All files at all levels uploaded with correct relative keys |
| `TestBackup_ProgressCallback` | Verify progress callback is called for each file | Callback invoked N times with increasing count |
| `TestBackup_UploadError` | Mock S3 client returns error on upload after all retries | Error is logged/returned, remaining files still attempted |
| `TestBackup_UploadRetrySuccess` | Upload fails then succeeds on retry | File is uploaded, retry logged in progress |
| `TestBackup_EmptySourceDir` | Source directory exists but is empty | No uploads attempted, no error |
| `TestBackup_SourceDirNotExist` | Source directory does not exist | Returns descriptive error |
| `TestCheckExistingBackup_ObjectsExist` | Check backup name that has existing objects | Returns `true` with correct count |
| `TestCheckExistingBackup_NoObjects` | Check backup name with no objects | Returns `false`, count = 0 |
| `TestClearBackup_DeletesAllObjects` | Clear a backup name with multiple objects | `DeleteAllWithPrefix` called with correct backup name |
| `TestBackup_GeneratesManifest` | Backup files and check manifest is generated | Manifest JSON file created at specified path |
| `TestBackup_ManifestContainsAllFiles` | Verify manifest has entries for all backed-up files | Each file has correct relative path and S3 key |
| `TestBackup_ManifestMD5Checksums` | Verify manifest MD5 values match actual file checksums | MD5s in manifest match computed MD5s |
| `TestBackup_Incremental_SkipsUnchanged` | Incremental backup with manifest where file MD5 matches | File is not re-uploaded |
| `TestBackup_Incremental_UploadsModified` | Incremental backup with manifest where file MD5 differs | File is uploaded and manifest entry updated |
| `TestBackup_Incremental_UploadsNew` | Incremental backup with a file not in the existing manifest | File is uploaded and added to manifest |
| `TestBackup_Incremental_DeletesRemoved` | Incremental backup where a manifest entry has no corresponding local file | S3 object deleted and entry removed from manifest |
| `TestBackup_Incremental_UpdatesManifest` | Incremental backup completes | Saved manifest contains unchanged + new + updated entries; deleted entries removed |
| `TestBackup_Incremental_ProgressCountsOnlyUploads` | Incremental backup with mix of changed, unchanged, and deleted files | Progress total counts only files in the upload list; skipped and deleted files excluded |
| `TestBackup_Incremental_CreatesNewDirPlaceholders` | Incremental backup adds files in a new subdirectory | Directory placeholder object created for new subdirectory; placeholder does not count toward progress |

---

### 4. `internal/restore/restore_test.go`

Test file location: `internal/restore/restore_test.go`
Uses: Mock `S3ClientAPI`, `t.TempDir()` for target directories

| Test Name | Description | Expected Result |
|-----------|-------------|-----------------|
| `TestRestore_AllObjects` | Restore all objects from S3 to local directory | All files created at correct local paths |
| `TestRestore_WithBackupName` | Restore objects stored under a backup name | Backup name stripped from keys when writing locally |
| `TestRestore_CreatesDirectories` | Target directory and subdirectories dont exist | All directories created via `MkdirAll` |
| `TestRestore_CreatesDirectoriesOnDemand` | S3 has no directory placeholder objects, only file objects with nested keys | Parent directories created on demand via `MkdirAll` before each file |
| `TestRestore_OverwritesExisting` | Target directory already has files at same paths | Existing files overwritten with S3 content |
| `TestRestore_DirectoryObjects` | S3 has a key ending with `/` representing a directory | Local directory created, no file written |
| `TestRestore_ProgressCallback` | Verify progress callback is called for each object | Callback invoked N times with increasing percentage |
| `TestRestore_DownloadError` | Mock S3 client returns error on download after all retries | Error logged, remaining files still attempted |
| `TestRestore_DownloadRetrySuccess` | Download fails then succeeds on retry | File is downloaded, retry logged |
| `TestRestore_EmptyBucket` | No objects returned from ListObjects | No files created, no error |
| `TestRestore_FileContentIntegrity` | Verify downloaded file content matches mock data | File bytes match expected content |
| `TestRestore_PreservesRelativePaths` | Objects have multi-level keys like `a/b/c/file.txt` | Full nested path recreated locally |
| `TestRestore_ManifestVerification_AllPass` | Restore with manifest where all MD5s match | All entries report pass, summary shows 100% |
| `TestRestore_ManifestVerification_SomeFail` | Restore with manifest where some MD5s mismatch | Failed entries reported, summary shows mismatch count |
| `TestRestore_ManifestVerification_NoManifest` | Restore without manifest path | Verification step skipped, no errors |
| `TestRestore_ManifestVerification_MissingFile` | Manifest references a file not downloaded | Verification reports missing file |

---

### 5. `internal/manifest/manifest_test.go`

Test file location: `internal/manifest/manifest_test.go`
Uses: `t.TempDir()` for file creation

| Test Name | Description | Expected Result |
|-----------|-------------|-----------------|
| `TestComputeMD5_KnownContent` | Compute MD5 of a file with known content | Returns expected hex digest |
| `TestComputeMD5_EmptyFile` | Compute MD5 of an empty file | Returns MD5 of empty input: `d41d8cd98f00b204e9800998ecf8427e` |
| `TestComputeMD5_FileNotFound` | Compute MD5 of a non-existent file | Returns descriptive error |
| `TestComputeMD5_LargeFile` | Compute MD5 of a file larger than read buffer | Returns correct digest, streams properly |
| `TestGenerate_MultipleFiles` | Generate manifest from a directory with multiple files | Manifest has correct entry count, all MD5s populated |
| `TestGenerate_WithBackupName` | Generate manifest with a backup name value | `BackupName` field set correctly, S3 keys include backup name |
| `TestGenerate_EmptyDirectory` | Generate manifest from empty directory | Manifest has empty Files slice |
| `TestSave_WritesJSON` | Save manifest to a path | File exists, contains valid JSON with expected structure |
| `TestSave_CreatesParentDirs` | Save to a path where parent dir does not exist | Parent directories created, file written |
| `TestLoad_ValidManifest` | Load a previously saved manifest | Manifest struct matches expected values |
| `TestLoad_FileNotFound` | Load from non-existent path | Returns descriptive error |
| `TestLoad_InvalidJSON` | Load a file with invalid JSON | Returns parse error |
| `TestVerify_AllMatch` | Verify manifest against matching local files | All results report pass |
| `TestVerify_SomeMismatch` | Verify with some files having different content | Mismatched files report fail with expected vs actual MD5 |
| `TestVerify_MissingLocalFile` | Verify with a manifest entry for a non-existent file | That entry reports failure with "file not found" |
| `TestDefaultFileName_Simple` | Generate filename from backup name | `"myproject"` → `"myproject.manifest.json"` |

---

### Mock S3 Client

A mock implementation of `S3ClientAPI` for testing:

```go
// Used in backup_test.go and restore_test.go

type MockS3Client struct {
    UploadedFiles     map[string]string   // key -> localPath
    DownloadHandler   func(ctx context.Context, bucket, key, localPath string) error
    ListObjectsResult []ObjectInfo
    ListObjectsErr    error
    UploadErr         error
    DownloadErr       error
    DeletedKeys       []string
    DeleteAllCalled   bool
    DeleteAllPrefix   string
}

func (m *MockS3Client) UploadFile(ctx context.Context, bucket, key, localPath string) (string, error) {
    if m.UploadErr != nil {
        return "", m.UploadErr
    }
    m.UploadedFiles[key] = localPath
    // Return a fake MD5 for testing; tests that need real MD5 can override via UploadHandler
    return "d41d8cd98f00b204e9800998ecf8427e", nil
}

func (m *MockS3Client) ListObjects(ctx context.Context, bucket, prefix string) ([]ObjectInfo, error) {
    return m.ListObjectsResult, m.ListObjectsErr
}

func (m *MockS3Client) DownloadFile(ctx context.Context, bucket, key, localPath string) error {
    if m.DownloadHandler != nil {
        return m.DownloadHandler(ctx, bucket, key, localPath)
    }
    return m.DownloadErr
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
```

---

### Test Data Fixtures

#### `testdata/valid.toml`

```toml
[s3]
endpoint    = "https://s3.example.com"
bucket      = "test-bucket"
region      = "us-east-1"
backup_name = "testbackup"

[credentials]
access_key = "test-access-key"
secret_key = "test-secret-key"
```

#### `testdata/missing_fields.toml`

```toml
[s3]
endpoint = "https://s3.example.com"
# bucket is missing
region   = "us-east-1"
# backup_name is missing

[credentials]
access_key = "test-access-key"
# secret_key is missing
```

#### `testdata/invalid.toml`

```
this is not valid TOML content [[[
```

#### `testdata/sample_tree/`

```
sample_tree/
├── file1.txt          # Contains: "hello world"
├── subdir/
│   └── file2.txt      # Contains: "nested content"
└── empty_dir/         # Empty directory
```

---

## Implementation Order

1. Initialize Go module and install dependencies
2. Config package — TOML parsing and validation
3. Config unit tests
4. S3 client interface and implementation — client setup with path-style addressing, streaming upload with MD5, and retry logic
5. S3 client and retry unit tests
6. Manifest package — streaming MD5 computation, manifest generation, saving, loading, verification
7. Manifest unit tests
8. Backup package — directory walk, backup-name cleanup, full and incremental modes, streaming upload with retry, manifest generation/update
9. Backup unit tests (including manifest generation tests and incremental backup tests)
10. Restore package — list objects, download with retry, manifest verification
11. Restore unit tests (including manifest verification tests)
12. TUI — main app layout with page navigation
13. TUI — backup view with file tree, manifest path input, confirmation modal, and progress
14. TUI — restore view with manifest path input and progress
15. Main.go — CLI parsing and bootstrap
16. Example config file and test data fixtures
17. Manual TUI testing and integration validation
