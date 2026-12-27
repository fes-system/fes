package main

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// useFastCPUs keeps the calling thread, which draws the menu, on the fast
// cores. The DE25's kernel takes all four for equal, and on a slow one a full
// page misses its draw budget. The other threads may still run anywhere: Go
// does not start threads from a locked one, so they do not inherit this.
func useFastCPUs(stderr io.Writer) {
	info, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return
	}
	cpus := fastCPUs(string(info))
	if len(cpus) == 0 {
		return
	}
	var set unix.CPUSet
	for _, cpu := range cpus {
		set.Set(cpu)
	}
	if err := unix.SchedSetaffinity(0, &set); err != nil {
		fmt.Fprintf(stderr, "keep the menu on the fast CPUs %v: %v\n", cpus, err)
		return
	}
	fmt.Fprintf(stderr, "menu runs on the fast CPUs %v\n", cpus)
}
