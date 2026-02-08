package s3client

import "context"

// ObjectInfo represents metadata about an S3 object returned by ListObjects.
type ObjectInfo struct {
	Key       string
	SizeBytes int64
}

// S3ClientAPI defines the interface for S3 operations, enabling mock injection
// in tests. Backup and restore packages accept this interface instead of the
// concrete Client struct.
type S3ClientAPI interface {
	// UploadFile opens the local file at localPath, streams its content to S3
	// via PutObject, and simultaneously computes the MD5 hex digest using
	// io.TeeReader (single-pass I/O). Returns the MD5 hex string on success.
	UploadFile(ctx context.Context, bucket, key, localPath string) (string, error)

	// DownloadFile downloads the S3 object identified by bucket/key and writes
	// it to localPath, overwriting any existing file.
	DownloadFile(ctx context.Context, bucket, key, localPath string) error

	// ListObjects calls ListObjectsV2 without a delimiter so all objects under
	// the prefix are returned as a flat list. Handles pagination automatically.
	ListObjects(ctx context.Context, bucket, prefix string) ([]ObjectInfo, error)

	// DeleteObject deletes a single S3 object identified by bucket/key.
	DeleteObject(ctx context.Context, bucket, key string) error

	// DeleteAllWithPrefix deletes all objects under a given prefix.
	DeleteAllWithPrefix(ctx context.Context, bucket, prefix string) error
}
