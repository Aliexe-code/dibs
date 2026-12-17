// SPDX-License-Identifier: Apache-2.0

// Package par holds a tiny bounded-concurrency helper shared by the packages
// that fan out GitHub API calls.
package par

import "sync"

// ForEach runs fn(0..n-1) with at most limit calls in flight and waits for
// all of them. A limit below 1 is treated as 1.
func ForEach(n, limit int, fn func(i int)) {
	sem := make(chan struct{}, max(limit, 1))
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			fn(i)
		})
	}
	wg.Wait()
}
