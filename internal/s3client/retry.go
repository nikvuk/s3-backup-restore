package s3client

import (
	"context"
	"fmt"
	"time"
)

const (
	// maxRetries is the number of retry attempts after the initial failure.
	maxRetries = 3
	// retryDelay is the duration to wait between retry attempts.
	retryDelay = 10 * time.Second
)

// withRetry executes the given operation, retrying up to maxRetries times with
// retryDelay between each attempt. If the context is cancelled during a delay,
// the context error is returned immediately. After all retries are exhausted,
// the last error is wrapped with the retry count.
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
