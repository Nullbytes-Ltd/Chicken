package pool

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func readSample() (sample, error) {
	var s sample
	cpu, err := os.ReadFile("/proc/stat")
	if err != nil {
		return s, err
	}
	fields := strings.Fields(strings.SplitN(string(cpu), "\n", 2)[0])
	if len(fields) < 9 || fields[0] != "cpu" {
		return s, errors.New("CPU counters unavailable")
	}
	for i, v := range fields[1:9] {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return s, err
		}
		s.total += n
		if i == 3 {
			s.idle = n
		}
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return s, err
	}
	for _, line := range strings.Split(string(mem), "\n") {
		if strings.HasPrefix(line, "MemAvailable:") {
			_, err = fmt.Sscanf(line, "MemAvailable: %d kB", &s.available)
			return s, err
		}
	}
	return s, errors.New("memory counters unavailable")
}
