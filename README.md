# S3 Backup & Restore

A terminal UI application built in Go using the **tview** library that allows users to back up files and directories from a local source directory to an S3-compatible bucket and restore backups from S3 to a local target directory.

## Features

- **Full Backup** — Upload all selected files and directories to S3 with automatic manifest generation
- **Incremental Backup** — Only upload new or modified files based on MD5 comparison with existing manifest
- **Manifest-based Integrity** — Each backup generates a JSON manifest with MD5 checksums for verification
- **Restore with Verification** — Optionally verify file integrity using the manifest during restore
- **S3-compatible** — Works with any S3-compatible provider (AWS S3, MinIO, DigitalOcean Spaces, etc.) via path-style addressing
- **Interactive TUI** — Navigate file trees, select/deselect files, and monitor progress in real-time

## Installation

### Prerequisites

- Go 1.24 or later
- Terminal with true color support (for best TUI experience)

### Build from Source

```bash
# Clone the repository
git clone <repository-url>
cd s3-backup-restore

# Build the binary
go build -o s3-backup-restore .

# Optionally install to PATH
go install .
```

## Configuration

The application requires a TOML configuration file. By default, it looks for `~/.s3-backup-restore.cfg`. You can override this with the `-config` or `-c` flag.

### Example Configuration

```toml
[s3]
endpoint    = "https://s3.amazonaws.com"
bucket      = "my-backup-bucket"
region      = "us-east-1"
backup_name = "myproject"   # Plain name used as the top-level S3 key prefix

[credentials]
access_key = "AKIAIOSFODNN7EXAMPLE"
secret_key = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
```

### Configuration Options

| Section | Field | Description |
|---------|-------|-------------|
| `s3` | `endpoint` | S3 endpoint URL (e.g., `https://s3.amazonaws.com`) |
| `s3` | `bucket` | S3 bucket name |
| `s3` | `region` | AWS region (e.g., `us-east-1`) |
| `s3` | `backup_name` | Required. Plain string identifier (no slashes) used as the S3 key prefix |
| `credentials` | `access_key` | AWS access key ID |
| `credentials` | `secret_key` | AWS secret access key |

### CLI Usage

```bash
# Use default config location (~/.s3-backup-restore.cfg)
./s3-backup-restore

# Specify custom config path
./s3-backup-restore -config /path/to/config.cfg
./s3-backup-restore -c /path/to/config.cfg
```

## Usage

### Main Menu

The application presents a simple menu with three options:

1. **Backup** — Navigate to the backup screen
2. **Restore** — Navigate to the restore screen
3. **Quit** — Exit the application

**Keyboard shortcuts:**
- `Ctrl+Q` — Quit application
- `Esc` — Return to main menu from any screen

### Backup Screen

1. **Source Directory** — Enter the path to the local directory you want to back up
2. **Load** — Click to load and display the directory tree
3. **File Selection** — Toggle files and directories to include/exclude from the backup
4. **Manifest Path** — Specify where to save the manifest file (defaults to source directory)
5. **Start Backup** — Begin the backup operation

#### Backup Options

If a backup already exists under the configured `backup_name`, you'll be prompted with three options:

- **Incremental** — Only upload new or modified files (requires existing manifest)
- **Full (overwrite)** — Delete all existing objects and upload everything fresh
- **Cancel** — Abort the backup

### Restore Screen

1. **Target Directory** — Enter the path where files will be restored
2. **Manifest File** — (Optional) Path to manifest file for integrity verification
3. **Start Restore** — Begin the restore operation

## Project Structure

```
s3-backup-restore/
├── main.go                          # Entry point, CLI flag parsing, app bootstrap
├── go.mod
├── go.sum
├── s3-backup-restore.cfg.example    # Example configuration file
├── README.md                        # This file
├── plans/
│   └── plan.md                      # Architecture plan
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
    │   ├── client.go                 # S3 client setup with path-style addressing, retry logic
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

## Technical Details

### S3 Key Structure

All files are stored under the configured `backup_name` prefix:

```
<backup_name>/<relative-path-from-source>
```

For example, with `backup_name = "myproject"` and a local file `docs/readme.md`, the S3 key becomes `myproject/docs/readme.md`.

### Manifest Format

The manifest is a JSON file that records every file in a backup:

```json
{
  "backup_name": "myproject",
  "bucket": "my-backup-bucket",
  "created_at": "2024-01-15T10:30:00Z",
  "files": [
    {
      "relative_path": "docs/readme.md",
      "s3_key": "myproject/docs/readme.md",
      "md5": "d41d8cd98f00b204e9800998ecf8427e",
      "size_bytes": 1234
    }
  ]
}
```

### Retry Logic

Upload and download operations use automatic retry with:
- **3 retry attempts** on failure
- **10-second delay** between retries
- Immediate cancellation if context is terminated

### Directory Placeholders

Empty directories are represented as zero-byte objects with a trailing `/` key (e.g., `myproject/empty_dir/`). These are used to preserve directory structure but do not count toward progress.

## Testing

Run all unit tests:

```bash
go test ./...
```

### Test Coverage

The project includes comprehensive unit tests for all packages:

- **Config** — 12 tests for loading and validation
- **S3 Client** — 10 tests for client setup, path-style addressing, and retry logic
- **Manifest** — 17 tests for MD5 computation, manifest generation, and verification
- **Backup** — 23 tests for full and incremental backup modes
- **Restore** — 16 tests for download and verification


## Dependencies

| Package | Purpose |
|---------|---------|
| [tview](https://github.com/rivo/tview) | Terminal UI framework |
| [go-toml](https://github.com/pelletier/go-toml) | TOML config file parsing |
| [aws-sdk-go-v2](https://github.com/aws/aws-sdk-go-v2) | AWS SDK for S3 operations |
| [tcell/v2](https://github.com/gdamore/tcell) | Terminal screen handling (tview dependency) |

## License

MIT License
