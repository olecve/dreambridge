package sysstat

import (
	"bufio"
	"bytes"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// macOS has no /proc, and its native counters (host_statistics) need cgo,
// so this reads the same numbers through sysctl, vm_stat and ps.

func run(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).Output()
}

func (s *Sampler) systemCPU() (float64, error) {
	ncpuOut, err := run("sysctl", "-n", "hw.ncpu")
	if err != nil {
		return 0, err
	}
	ncpu, err := strconv.Atoi(strings.TrimSpace(string(ncpuOut)))
	if err != nil || ncpu < 1 {
		return 0, fmt.Errorf("bad hw.ncpu %q", ncpuOut)
	}
	// ps reports each process's recent CPU use in % of one core.
	out, err := run("ps", "-A", "-o", "%cpu=")
	if err != nil {
		return 0, err
	}
	var sum float64
	for _, f := range strings.Fields(string(out)) {
		v, _ := strconv.ParseFloat(strings.ReplaceAll(f, ",", "."), 64)
		sum += v
	}
	return sum / float64(ncpu), nil
}

func memory() (used, total uint64, err error) {
	out, err := run("sysctl", "-n", "hw.memsize")
	if err != nil {
		return 0, 0, err
	}
	if total, err = strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64); err != nil {
		return 0, 0, fmt.Errorf("bad hw.memsize %q", out)
	}
	vm, err := run("vm_stat")
	if err != nil {
		return 0, 0, err
	}
	pageSize, pages := parseVMStat(vm)
	// Like Activity Monitor's "Memory Used": app memory, wired memory and
	// the memory held by the compressor.
	usedPages := pages["Anonymous pages"] - pages["Pages purgeable"] + pages["Pages wired down"] + pages["Pages occupied by compressor"]
	if pages["Anonymous pages"] == 0 { // older vm_stat output
		usedPages = pages["Pages active"] + pages["Pages wired down"] + pages["Pages occupied by compressor"]
	}
	return min(usedPages*pageSize, total), total, nil
}

// parseVMStat reads vm_stat's page size and its "Name: N." lines.
func parseVMStat(out []byte) (pageSize uint64, pages map[string]uint64) {
	pageSize, pages = 4096, map[string]uint64{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if i := strings.Index(line, "page size of "); i >= 0 {
			fmt.Sscanf(line[i:], "page size of %d bytes", &pageSize)
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
		if err == nil {
			pages[strings.Trim(strings.TrimSpace(name), `"`)] = n
		}
	}
	return pageSize, pages
}

func (s *Sampler) process(pid int) (float64, uint64, error) {
	out, err := run("ps", "-o", "%cpu=,rss=", "-p", strconv.Itoa(pid))
	if err != nil {
		return 0, 0, err // the process has exited
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return 0, 0, fmt.Errorf("unexpected ps output %q", out)
	}
	cpu, _ := strconv.ParseFloat(strings.ReplaceAll(f[0], ",", "."), 64)
	rssKB, _ := strconv.ParseUint(f[1], 10, 64)
	return cpu, rssKB * 1024, nil
}
