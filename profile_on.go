//go:build profile

package main

// Built with -tags profile, SHIPTOP_CPUPROFILE=file writes a CPU profile of the session
// (go tool pprof shiptop file). Release builds don't contain this.

import (
	"os"
	"runtime/pprof"
)

func init() {
	if p := os.Getenv("SHIPTOP_CPUPROFILE"); p != "" {
		if f, err := os.Create(p); err == nil {
			pprof.StartCPUProfile(f)
			stopProfile = func() { pprof.StopCPUProfile(); f.Close() }
		}
	}
}
