package main

import (
	"fmt"
	"io"
	"sort"
	"time"
)

// costReport is shiptop --cost: how long each source of data and each kind of frame takes on this
// machine, to see where shiptop's own CPU time goes.
func costReport() int {
	S.Info = sysInfo()
	nbInit()
	update() // primes the counters; rates need two samples
	costs = map[string][]time.Duration{}
	const n = 10
	fmt.Printf("shiptop %s · %s · %d updates, one per second\n\n", version, S.Info.CPU, n)
	for i := 0; i < n; i++ {
		time.Sleep(time.Second)
		update()
	}
	var names []string
	for k := range costs {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return median(costs[names[i]]) > median(costs[names[j]]) })
	var total time.Duration
	fmt.Printf("%-24s %10s %10s\n", "data source", "median", "max")
	for _, k := range names {
		m, mx := median(costs[k]), maxDur(costs[k])
		total += m
		fmt.Printf("%-24s %8.2fms %8.2fms\n", k, ms(m), ms(mx))
	}
	fmt.Printf("%-24s %8.2fms   = %.2f%% of one core at one update per second\n\n", "all", ms(total), ms(total)/10)
	costs = nil

	var sc Screen
	sc.Resize(160, 45)
	L.W, L.H = 160, 45
	frame := func(f func()) time.Duration {
		var d []time.Duration
		for i := 0; i < 30; i++ {
			t0 := time.Now()
			f()
			sc.Flush(io.Discard)
			d = append(d, time.Since(t0))
		}
		return median(d)
	}
	full := frame(func() { nbCache.key = [4]int{}; draw(&sc) })
	fmt.Printf("%-24s %8.2fms   (160×45, built-in layout)\n", "full frame", ms(full))
	base := append([]Cell(nil), sc.C...)
	for i, m := range pixModes {
		V.Pix = i
		anim := frame(func() { V.Yaw += .02; nbCache.key = [4]int{}; drawAnimated(&sc, base) })
		fmt.Printf("%-24s %8.2fms   = %.2f%% of one core at 15 frames per second\n", "notebook frame "+m.Name, ms(anim), ms(anim)*15/10)
	}
	return 0
}

func median(d []time.Duration) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

func maxDur(d []time.Duration) time.Duration {
	m := time.Duration(0)
	for _, x := range d {
		if x > m {
			m = x
		}
	}
	return m
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
