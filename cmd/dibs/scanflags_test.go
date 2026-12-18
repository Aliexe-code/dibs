// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"io"
	"testing"
)

func TestAddScanFlags(t *testing.T) {
	for _, tc := range []struct {
		args        []string
		retries     int
		maxRequests int64
		ok          bool
	}{
		{nil, 1, 0, true},
		{[]string{"--retry-failed", "3", "--max-requests", "50"}, 3, 50, true},
		{[]string{"--retry-failed", "0"}, 0, 0, true},
		{[]string{"--retry-failed", "-1"}, -1, 0, false},
		{[]string{"--max-requests", "-1"}, 1, -1, false},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		scan := addScanFlags(fs, "help for max-requests")
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		opts, ok := scan()
		if ok != tc.ok || (ok && (opts.Retries != tc.retries || opts.MaxRequests != tc.maxRequests)) {
			t.Errorf("%v: options = %+v, ok = %v; want retries %d, max %d, ok %v", tc.args, opts, ok, tc.retries, tc.maxRequests, tc.ok)
		}
		if got := fs.Lookup("max-requests").Usage; got != "help for max-requests" {
			t.Errorf("max-requests usage = %q", got)
		}
	}
}
