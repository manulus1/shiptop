//go:build linux

package main

import "time"

var t0 = time.Now()

// hires is a precise clock for shiptop --cost.
func hires() time.Duration { return time.Since(t0) }
