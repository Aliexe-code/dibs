// SPDX-License-Identifier: Apache-2.0

// Package par holds a tiny bounded-concurrency helper shared by the packages
// that fan out GitHub API calls.
package par

import "sync"

// ForEach runs fn(0..n-1) with at most limit calls in flight and waits for
// all of them. A limit below 1 is treated as 1.
func ForEach(n, limit int, fn func(i int)) {
	if n <= 0 {
		return
	}
	workers := min(max(limit, 1), n)
	jobs := make(chan int)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for i := range jobs {
				fn(i)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}
