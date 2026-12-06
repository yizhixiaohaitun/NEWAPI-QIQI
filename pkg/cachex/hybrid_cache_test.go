package cachex

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
	"github.com/stretchr/testify/require"
)

func TestHybridCacheUniqueOriginFailsClosed(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			cfg := HybridCacheConfig[int]{
				Namespace:  Namespace(fmt.Sprintf("test:responses-origin:%d", time.Now().UnixNano())),
				RedisCodec: IntCodec{},
				Memory:     func() *hot.HotCache[string, int] { return hot.NewHotCache[string, int](hot.LRU, 16).Build() },
			}
			if backend == "redis" {
				addr := os.Getenv("TEST_REDIS_ADDR")
				if addr == "" {
					t.Skip("set TEST_REDIS_ADDR to the isolated Redis fixture")
				}
				cfg.Redis = redis.NewClient(&redis.Options{Addr: addr})
				t.Cleanup(func() { require.NoError(t, cfg.Redis.Close()) })
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				require.NoError(t, cfg.Redis.Ping(ctx).Err())
			}
			cache := NewHybridCache(cfg)
			secondWriter := cache
			if cfg.Redis != nil {
				// No shared Go lock between gateways using Redis.
				secondWriter = NewHybridCache(cfg)
			}
			t.Cleanup(func() { _, err := cache.DeleteMany([]string{"alias", "unique"}); require.NoError(t, err) })
			const marker = -1
			const ttl = time.Minute
			want := func(key string, id int) {
				t.Helper()
				got, found, err := cache.Get(key)
				require.NoError(t, err)
				require.True(t, found)
				require.Equal(t, id, got)
			}
			require.NoError(t, cache.RecordUniqueWithTTL("unique", 1, marker, ttl))
			require.NoError(t, secondWriter.RecordUniqueWithTTL("unique", 1, marker, ttl))
			want("unique", 1)

			const num = 24
			done := make(chan error, num)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for id := 1; id <= num; id++ {
				writer := cache
				if id%2 == 0 {
					writer = secondWriter
				}
				wg.Add(1)
				go func(id int, writer *HybridCache[int]) {
					defer wg.Done()
					<-start
					done <- writer.RecordUniqueWithTTL("alias", id, marker, ttl)
				}(id, writer)
			}
			close(start)
			wg.Wait()
			close(done)
			for err := range done {
				require.NoError(t, err)
			}
			want("alias", marker)
			for _, id := range []int{1, num, num + 1} {
				require.NoError(t, secondWriter.RecordUniqueWithTTL("alias", id, marker, ttl))
				want("alias", marker)
			}
			want("unique", 1)
			require.NoError(t, cache.RecordUniqueWithTTL("alias", 1, marker, 100*time.Millisecond))
			require.Eventually(t, func() bool { _, found, err := cache.Get("alias"); return err == nil && !found }, 3*time.Second, 10*time.Millisecond)
			require.NoError(t, cache.RecordUniqueWithTTL("alias", num+1, marker, ttl))
			want("alias", num+1)
		})
	}
}
