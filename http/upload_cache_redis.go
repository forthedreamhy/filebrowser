package fbhttp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// redisUploadCache is an upload cache for multi replica deployments
type redisUploadCache struct {
	client *redis.Client
}

var errUploadStore = errors.New("upload metadata temporarily unavailable")

func newRedisUploadCache(redisURL string) (*redisUploadCache, error) {
	if redisURL == "" {
		return nil, fmt.Errorf("redis URL is required")
	}

	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		// URL parse errors may echo the entire credential-bearing URL at startup.
		return nil, errors.New("invalid redis URL")
	}

	client := redis.NewClient(opts)

	// Test connection
	if err := client.Ping(context.Background()).Err(); err != nil {
		return nil, fmt.Errorf("failed to connect to redis: %w", err)
	}

	return &redisUploadCache{client: client}, nil
}

func (c *redisUploadCache) filePathKey(filePath string) string {
	return "filebrowser:upload:" + filePath
}

// Register stores the upload length. The scoped removal callback is unused by
// the redis backend, which does not delete partial files on eviction.
func (c *redisUploadCache) Register(filePath string, fileSize int64, _ func() error) error {
	err := c.client.Set(context.Background(), c.filePathKey(filePath), fileSize, uploadCacheTTL).Err()
	if err != nil {
		return errUploadStore
	}
	return nil
}

func (c *redisUploadCache) Complete(filePath string) error {
	err := c.client.Del(context.Background(), c.filePathKey(filePath)).Err()
	if err != nil {
		return errUploadStore
	}
	return nil
}

func (c *redisUploadCache) GetLength(filePath string) (int64, error) {
	result, err := c.client.Get(context.Background(), c.filePathKey(filePath)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, fmt.Errorf("no active upload found for the given path")
		}
		return 0, errUploadStore
	}

	size, err := strconv.ParseInt(result, 10, 64)
	if err != nil || size < 0 {
		return 0, errUploadStore
	}

	if ok, err := c.client.Expire(context.Background(), c.filePathKey(filePath), uploadCacheTTL).Result(); err != nil || !ok {
		return 0, errUploadStore
	}

	return size, nil
}

func (c *redisUploadCache) Touch(filePath string) {
	err := c.client.Expire(context.Background(), c.filePathKey(filePath), uploadCacheTTL).Err()
	if err != nil {
		log.Printf("failed to touch upload in redis cache: %T", err)
	}
}

func (c *redisUploadCache) Close() {
	c.client.Close()
}
