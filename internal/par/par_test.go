// SPDX-License-Identifier: Apache-2.0

package par

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestForEachRunsEveryIndexOnce(t *testing.T) {
	var hits [20]atomic.Int32
	ForEach(len(hits), 3, func(i int) { hits[i].Add(1) })
	for i := range hits {
		if hits[i].Load() != 1 {
			t.Errorf("index %d ran %d times, want 1", i, hits[i].Load())
		}
	}
}

func TestForEachBoundsConcurrency(t *testing.T) {
	var cur, peak atomic.Int32
	ForEach(12, 4, func(int) {
		n := cur.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		cur.Add(-1)
	})
	if peak.Load() > 4 {
		t.Errorf("peak concurrency = %d, want <= 4", peak.Load())
	}
}

func TestForEachZeroItemsAndBadLimit(t *testing.T) {
	ForEach(0, 4, func(int) { t.Error("fn called with n=0") })
	var n atomic.Int32
	ForEach(3, 0, func(int) { n.Add(1) })
	if n.Load() != 3 {
		t.Errorf("ran %d times with limit 0, want 3", n.Load())
	}
}
