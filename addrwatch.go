package main

import (
	"context"
	"time"
)

// watchAddrs calls reconcile once and then every interval until ctx
// is done. With an interval of 0 reconcile is only called once.
func watchAddrs(ctx context.Context, interval time.Duration, reconcile func()) {
	reconcile()

	if interval <= 0 {
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcile()
		}
	}
}
