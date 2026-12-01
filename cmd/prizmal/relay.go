package main

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/PrizmalAi/prizmal-cli/internal/device"
	"github.com/PrizmalAi/prizmal-cli/internal/envconfig"
	"github.com/PrizmalAi/prizmal-cli/internal/relay"
)

func newLaunchRelay(deviceMode bool, switchKey string, opts ...relay.Option) (*relay.Relay, error) {
	upstream := envconfig.UnversionedBaseURL()
	token, err := launchTokenSource(deviceMode, switchKey)
	if err != nil {
		return nil, err
	}
	r, err := relay.New(upstream, token, opts...)
	if err != nil {
		return nil, fmt.Errorf("start loopback relay: %w", err)
	}
	return r, nil
}

func launchTokenSource(deviceMode bool, switchKey string) (relay.TokenSource, error) {
	if !deviceMode {
		return func(context.Context) (string, error) {
			return switchKey, nil
		}, nil
	}

	key, err := device.LoadKey()
	if err != nil {
		return nil, err
	}
	client := device.NewClient(envconfig.BaseURL())
	dir, err := device.Dir()
	if err != nil {
		return nil, err
	}
	var tokenMu sync.Mutex
	return func(ctx context.Context) (string, error) {
		// Parallel harness requests share one cache file. Serialize cache
		// reads, refreshes, and writes inside this launch.
		tokenMu.Lock()
		defer tokenMu.Unlock()

		// On a 401 the bearer that request carried was refused, so that token
		// must not be reused. The relay names it, because the cache may already
		// hold a token a parallel request wrote, and that newer token is what
		// the replay needs: refusing the cache's token instead would refresh
		// again and hit the Switch's one-refresh-per-30-seconds rule.
		refused := relay.RefusedToken(ctx)
		load := func() *device.CachedToken {
			cached, err := device.LoadCachedToken()
			if err != nil {
				return nil
			}
			if cached != nil && refused != "" && cached.Token == refused {
				return nil
			}
			return cached
		}
		value, _, err := device.HelperToken(client, key, time.Now(),
			device.TokenCache{Dir: dir, Load: load})
		if err != nil {
			return "", err
		}
		return value, nil
	}, nil
}
