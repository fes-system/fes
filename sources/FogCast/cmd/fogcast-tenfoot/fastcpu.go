package main

import (
	"strconv"
	"strings"
)

// cortexA55 is the CPU part of the DE25's two slower cores, as /proc/cpuinfo
// prints it. The other two are Cortex-A76.
const cortexA55 = "0xd05"

// fastCPUs returns the CPUs of a mixed machine that are not Cortex-A55, from
// the text of /proc/cpuinfo. It returns nil where there is nothing to choose.
func fastCPUs(cpuinfo string) []int {
	var fast []int
	slow, cpu := false, -1
	for _, line := range strings.Split(cpuinfo, "\n") {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "processor":
			n, err := strconv.Atoi(value)
			if err != nil {
				return nil
			}
			cpu = n
		case "CPU part":
			if cpu < 0 {
				return nil
			}
			if value == cortexA55 {
				slow = true
			} else {
				fast = append(fast, cpu)
			}
		}
	}
	if !slow {
		return nil
	}
	return fast
}
