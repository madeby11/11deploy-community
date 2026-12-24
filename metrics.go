package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type hostSamples struct {
	mu          sync.Mutex
	last        time.Time
	busy, total uint64
	percent     *float64
}
type capacity struct {
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}
type metrics struct {
	OS       string    `json:"os"`
	Arch     string    `json:"arch"`
	CPUs     int       `json:"cpus"`
	CPU      *float64  `json:"cpu"`
	Memory   *capacity `json:"memory"`
	Disk     *capacity `json:"disk"`
	Uptime   *float64  `json:"uptime"`
	Load     *float64  `json:"load"`
	PanelRSS *uint64   `json:"panelRss"`
}

func procField(data, key string) *uint64 {
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != key+":" || fields[2] != "kB" {
			continue
		}
		n, err := strconv.ParseUint(fields[1], 10, 54)
		if err == nil {
			n *= 1024
			return &n
		}
	}
	return nil
}
func firstNumber(data string) *float64 {
	fields := strings.Fields(data)
	if len(fields) > 0 {
		n, err := strconv.ParseFloat(fields[0], 64)
		if err == nil && n >= 0 {
			return &n
		}
	}
	return nil
}

// The first eight counters exclude guest time, already included in user/nice.
func (s *hostSamples) cpu(data string, now time.Time) *float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.last) < time.Second {
		return s.percent
	}
	line, _, _ := strings.Cut(data, "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return nil
	}
	var total, busy uint64
	for i, tick := range f[1:9] {
		n, err := strconv.ParseUint(tick, 10, 64)
		if err != nil {
			return nil
		}
		total += n
		if i != 3 && i != 4 {
			busy += n
		}
	}
	s.percent = nil
	if s.total > 0 && total > s.total && busy >= s.busy && busy-s.busy <= total-s.total && now.Sub(s.last) < 30*time.Second {
		percent := 100 * float64(busy-s.busy) / float64(total-s.total)
		s.percent = &percent
	}
	s.busy, s.total, s.last = busy, total, now
	return s.percent
}
func (s *hostSamples) snapshot(root string) metrics {
	return s.collect(root, "/proc", time.Now())
}
func (s *hostSamples) collect(root, proc string, now time.Time) metrics {
	read := func(name string) string { data, _ := os.ReadFile(filepath.Join(proc, name)); return string(data) }
	m := metrics{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), CPU: s.cpu(read("stat"), now), Uptime: firstNumber(read("uptime")), Load: firstNumber(read("loadavg")), PanelRSS: procField(read("self/status"), "VmRSS")}
	mem := read("meminfo")
	total, available := procField(mem, "MemTotal"), procField(mem, "MemAvailable")
	if total != nil && available != nil && *total > 0 && *available <= *total {
		m.Memory = &capacity{*total - *available, *total}
	}
	var stat syscall.Statfs_t
	if syscall.Statfs(root, &stat) == nil && stat.Blocks > 0 && stat.Bfree <= stat.Blocks {
		m.Disk = &capacity{(stat.Blocks - stat.Bfree) * uint64(stat.Bsize), stat.Blocks * uint64(stat.Bsize)}
	}
	return m
}
