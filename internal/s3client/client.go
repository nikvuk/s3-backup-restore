package s3client

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	appconfig "s3-backup-restore/internal/config"
)

// Client is a concrete implementation of S3ClientAPI backed by the AWS SDK v2.
type Client struct {
	s3     *s3.Client
	config *appconfig.Config
}

// Ensure Client implements S3ClientAPI at compile time.
var _ S3ClientAPI = (*Client)(nil)

// NewClient creates a new S3 client configured with static credentials,
// a custom endpoint, and path-style addressing from the application config.
func NewClient(ctx context.Context, cfg *appconfig.Config) (*Client, error) {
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
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	s3Client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(cfg.S3.Endpoint)
		o.UsePathStyle = true
	})

	return &Client{
		s3:     s3Client,
		config: cfg,
	}, nil
}

// UploadFile opens the local file at localPath, streams its content to S3 via
// PutObject, and simultaneously computes the MD5 hex digest using io.TeeReader
// (single-pass I/O). Each retry re-opens the file from the beginning so the
// returned MD5 always corresponds to the successfully uploaded content.
func (c *Client) UploadFile(ctx context.Context, bucket, key, localPath string) (string, error) {
	var md5Hex string

	err := withRetry(ctx, func() error {
		f, err := os.Open(localPath)
		if err != nil {
			return fmt.Errorf("failed to open file %q: %w", localPath, err)
		}
		defer f.Close()

		hash := md5.New()
		reader := io.TeeReader(f, hash)

		stat, err := f.Stat()
		if err != nil {
			return fmt.Errorf("failed to stat file %q: %w", localPath, err)
		}

		_, err = c.s3.PutObject(ctx, &s3.PutObjectInput{
			Bucket:        aws.String(bucket),
			Key:           aws.String(key),
			Body:          reader,
			ContentLength: aws.Int64(stat.Size()),
		})
		if err != nil {
			return fmt.Errorf("failed to upload %q to s3://%s/%s: %w", localPath, bucket, key, err)
		}

		md5Hex = hex.EncodeToString(hash.Sum(nil))
		return nil
	})

	return md5Hex, err
}

// DownloadFile downloads the S3 object identified by bucket/key and writes it
// to localPath, overwriting any existing file. Uses retry logic for resilience.
func (c *Client) DownloadFile(ctx context.Context, bucket, key, localPath string) error {
	return withRetry(ctx, func() error {
		resp, err := c.s3.GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(bucket),
			Key:    aws.String(key),
		})
		if err != nil {
			return fmt.Errorf("failed to download s3://%s/%s: %w", bucket, key, err)
		}
		defer resp.Body.Close()

		// Ensure parent directory exists.
		dir := filepath.Dir(localPath)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create directory %q: %w", dir, err)
		}

		f, err := os.Create(localPath)
		if err != nil {
			return fmt.Errorf("failed to create file %q: %w", localPath, err)
		}
		defer f.Close()

		if _, err := io.Copy(f, resp.Body); err != nil {
			return fmt.Errorf("failed to write file %q: %w", localPath, err)
		}

		return nil
	})
}

// ListObjects calls ListObjectsV2 without a delimiter so all objects under the
// prefix are returned as a flat list. Handles pagination: if the response is
// truncated, continues fetching with the ContinuationToken until all objects
// are retrieved.
func (c *Client) ListObjects(ctx context.Context, bucket, prefix string) ([]ObjectInfo, error) {
	var objects []ObjectInfo

	// Ensure prefix ends with "/" so we only match the exact prefix directory.
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	}

	for {
		resp, err := c.s3.ListObjectsV2(ctx, input)
		if err != nil {
			return nil, fmt.Errorf("failed to list objects in s3://%s/%s: %w", bucket, prefix, err)
		}

		for _, obj := range resp.Contents {
			objects = append(objects, ObjectInfo{
				Key:       aws.ToString(obj.Key),
				SizeBytes: aws.ToInt64(obj.Size),
			})
		}

		if !aws.ToBool(resp.IsTruncated) {
			break
		}
		input.ContinuationToken = resp.NextContinuationToken
	}

	return objects, nil
}

// DeleteObject deletes a single S3 object identified by bucket/key.
func (c *Client) DeleteObject(ctx context.Context, bucket, key string) error {
	_, err := c.s3.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("failed to delete s3://%s/%s: %w", bucket, key, err)
	}
	return nil
}

// DeleteAllWithPrefix deletes all objects under a given prefix. It lists all
// objects with the prefix and deletes each one individually.
func (c *Client) DeleteAllWithPrefix(ctx context.Context, bucket, prefix string) error {
	objects, err := c.ListObjects(ctx, bucket, prefix)
	if err != nil {
		return fmt.Errorf("failed to list objects for deletion: %w", err)
	}

	for _, obj := range objects {
		if err := c.DeleteObject(ctx, bucket, obj.Key); err != nil {
			return fmt.Errorf("failed to delete object %q during prefix cleanup: %w", obj.Key, err)
		}
	}

	return nil
}

// BuildS3Key computes the S3 key for a file given the backup name and its
// relative path within the source directory.
func BuildS3Key(backupName, relativePath string) string {
	return backupName + "/" + filepath.ToSlash(relativePath)
}

// StripBackupName removes the backup name prefix from an S3 key to derive the
// local relative path.
func StripBackupName(backupName, s3Key string) string {
	prefix := backupName + "/"
	return strings.TrimPrefix(s3Key, prefix)
}
