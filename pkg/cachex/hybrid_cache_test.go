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

func TestHybridCacheKeepsFirstOrigin(t *testing.T) {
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
			t.Cleanup(func() { _, err := cache.DeleteMany([]string{"alias"}); require.NoError(t, err) })
			const num = 24
			type result struct {
				channel  int
				accepted bool
				err      error
			}
			done := make(chan result, num)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for id := 1; id <= num; id++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					accepted, err := cache.SetIfAbsentOrSameWithTTL("alias", id, time.Minute)
					done <- result{id, accepted, err}
				}()
			}
			close(start)
			wg.Wait()
			close(done)
			winners := []int{}
			for r := range done {
				require.NoError(t, r.err)
				if r.accepted {
					winners = append(winners, r.channel)
				}
			}
			require.Len(t, winners, 1)
			id, found, err := cache.Get("alias")
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, winners[0], id)
			ok, err := cache.SetIfAbsentOrSameWithTTL("alias", num+1, 10*time.Millisecond)
			require.NoError(t, err)
			require.False(t, ok)
			ok, err = cache.SetIfAbsentOrSameWithTTL("alias", id, 30*time.Millisecond)
			require.NoError(t, err)
			require.True(t, ok)
			require.Eventually(t, func() bool { _, found, err := cache.Get("alias"); return err == nil && !found }, time.Second, 10*time.Millisecond)
			ok, err = cache.SetIfAbsentOrSameWithTTL("alias", num+1, time.Minute)
			require.NoError(t, err)
			require.True(t, ok)
		})
	}
}
