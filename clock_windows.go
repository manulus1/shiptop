//go:build windows

package main

import (
	"time"
	"unsafe"
)

var (
	pQPC  = modK32.NewProc("QueryPerformanceCounter")
	pQPF  = modK32.NewProc("QueryPerformanceFrequency")
	qpcHz = func() int64 {
		var f int64
		pQPF.Call(uintptr(unsafe.Pointer(&f)))
		return f
	}()
)

// hires is a precise clock for shiptop --cost (Go's clock on Windows ticks too coarsely for
// measuring things that take well under a millisecond).
func hires() time.Duration {
	var c int64
	pQPC.Call(uintptr(unsafe.Pointer(&c)))
	if qpcHz <= 0 {
		return time.Duration(time.Now().UnixNano())
	}
	return time.Duration(c/qpcHz*1e9 + c%qpcHz*1e9/qpcHz)
}
