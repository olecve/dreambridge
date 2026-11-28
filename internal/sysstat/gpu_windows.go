package sysstat

import (
	"fmt"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

// Windows publishes GPU load and memory as performance counters (the source
// of Task Manager's GPU page). DXGI names the adapters and gives their
// dedicated memory. Both are matched by the adapter's LUID.

var (
	pdh                             = syscall.NewLazyDLL("pdh.dll")
	procPdhOpenQueryW               = pdh.NewProc("PdhOpenQueryW")
	procPdhCloseQuery               = pdh.NewProc("PdhCloseQuery")
	procPdhAddEnglishCounterW       = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData         = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArray = pdh.NewProc("PdhGetFormattedCounterArrayW")

	dxgi                   = syscall.NewLazyDLL("dxgi.dll")
	procCreateDXGIFactory1 = dxgi.NewProc("CreateDXGIFactory1")
	iidIDXGIFactory1       = syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
)

const (
	pdhFmtDouble = 0x00000200
	pdhMoreData  = 0x800007D2
)

type gpuState struct {
	lhm      lhmReader // temperature and power, if LibreHardwareMonitor runs
	query    uintptr
	engines  uintptr
	memory   uintptr
	opened   bool
	failed   bool
	adapters []dxgiAdapter
}

type dxgiAdapter struct {
	luid      string // "0x00000000_0x0000d1b2", as in counter instance names
	name      string
	dedicated uint64
}

func (s *gpuState) open() bool {
	if s.opened || s.failed {
		return s.opened
	}
	s.adapters = listAdapters()
	if r, _, _ := procPdhOpenQueryW.Call(0, 0, uintptr(unsafe.Pointer(&s.query))); r != 0 {
		s.failed = true
		return false
	}
	add := func(path string, h *uintptr) bool {
		p, _ := syscall.UTF16PtrFromString(path)
		r, _, _ := procPdhAddEnglishCounterW.Call(s.query, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(h)))
		return r == 0
	}
	if !add(`\GPU Engine(*)\Utilization Percentage`, &s.engines) {
		s.close()
		s.failed = true // older Windows, or no GPU counters
		return false
	}
	add(`\GPU Adapter Memory(*)\Dedicated Usage`, &s.memory)
	procPdhCollectQueryData.Call(s.query) // rates need a first sample
	s.opened = true
	return true
}

// close frees the counter query and its counters.
func (s *gpuState) close() {
	if s.query != 0 {
		procPdhCloseQuery.Call(s.query)
	}
	s.query, s.engines, s.memory, s.opened = 0, 0, 0, false
}

func (s *gpuState) read() []GPU {
	if !s.open() {
		return nil
	}
	if r, _, _ := procPdhCollectQueryData.Call(s.query); r != 0 {
		return nil
	}
	// Load per adapter: per engine type, the sum over processes; the busiest
	// engine type is the adapter's load, as Task Manager shows it.
	perType := map[string]map[string]float64{} // luid → engine type → %
	for name, v := range counterArray(s.engines) {
		luid, typ := engineInstance(name)
		if luid == "" {
			continue
		}
		if perType[luid] == nil {
			perType[luid] = map[string]float64{}
		}
		perType[luid][typ] += v
	}
	mem := map[string]float64{}
	if s.memory != 0 {
		for name, v := range counterArray(s.memory) {
			if luid := luidOf(name); luid != "" {
				mem[luid] += v
			}
		}
	}

	var out []GPU
	seen := map[string]bool{}
	addGPU := func(luid, name string, total uint64) {
		g := newGPU(name)
		if types, ok := perType[luid]; ok {
			g.Busy = 0
			for _, v := range types {
				g.Busy = max(g.Busy, min(v, 100))
			}
		}
		if v, ok := mem[luid]; ok {
			g.MemUsed = uint64(v)
		}
		g.MemTotal = total
		if g.Known() {
			out = append(out, g)
		}
		seen[luid] = true
	}
	for _, a := range s.adapters {
		addGPU(a.luid, a.name, a.dedicated)
	}
	for luid := range perType { // adapters DXGI did not list
		if !seen[luid] {
			addGPU(luid, "GPU "+luid, 0)
		}
	}
	return mergeLHM(out, s.lhm.read())
}

var engineRe = regexp.MustCompile(`luid_(0x[0-9a-fA-F]+_0x[0-9a-fA-F]+).*engtype_(.+)$`)
var luidRe = regexp.MustCompile(`luid_(0x[0-9a-fA-F]+_0x[0-9a-fA-F]+)`)

// engineInstance splits "pid_1_luid_0x00000000_0x0000D1B2_phys_0_eng_0_engtype_3D".
func engineInstance(name string) (luid, typ string) {
	m := engineRe.FindStringSubmatch(name)
	if m == nil {
		return "", ""
	}
	return strings.ToLower(m[1]), m[2]
}

func luidOf(name string) string {
	m := luidRe.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

type pdhFmtCounterValueItemDouble struct {
	Name   *uint16
	Status uint32
	_      uint32 // padding before the 8-byte value
	Value  float64
}

// counterArray reads every instance of a wildcard counter.
func counterArray(counter uintptr) map[string]float64 {
	var size, count uint32
	r, _, _ := procPdhGetFormattedCounterArray.Call(counter, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != pdhMoreData || size == 0 {
		return nil
	}
	buf := make([]byte, size)
	r, _, _ = procPdhGetFormattedCounterArray.Call(counter, pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 {
		return nil
	}
	items := unsafe.Slice((*pdhFmtCounterValueItemDouble)(unsafe.Pointer(&buf[0])), count)
	out := make(map[string]float64, count)
	for _, it := range items {
		if it.Status == 0 {
			out[utf16PtrToString(it.Name)] = it.Value
		}
	}
	return out
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var s []uint16
	for ptr := unsafe.Pointer(p); ; ptr = unsafe.Add(ptr, 2) {
		c := *(*uint16)(ptr)
		if c == 0 {
			break
		}
		s = append(s, c)
	}
	return syscall.UTF16ToString(s)
}

// dxgiAdapterDesc1 is DXGI_ADAPTER_DESC1.
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID, DeviceID    uint32
	SubSysID, Revision    uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	LuidLow               uint32
	LuidHigh              int32
	Flags                 uint32
}

const dxgiAdapterFlagSoftware = 2

// listAdapters asks DXGI for the graphics adapters, through the COM
// interfaces' function tables: IDXGIFactory1::EnumAdapters1 is entry 12,
// IDXGIAdapter1::GetDesc1 entry 10, Release entry 2.
func listAdapters() []dxgiAdapter {
	var factory uintptr
	if r, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); r != 0 || factory == 0 {
		return nil
	}
	defer comCall(factory, 2)
	var out []dxgiAdapter
	for i := uintptr(0); i < 16; i++ {
		var adapter uintptr
		if r := comCall(factory, 12, i, uintptr(unsafe.Pointer(&adapter))); r != 0 || adapter == 0 {
			break
		}
		var desc dxgiAdapterDesc1
		r := comCall(adapter, 10, uintptr(unsafe.Pointer(&desc)))
		comCall(adapter, 2)
		if r != 0 || desc.Flags&dxgiAdapterFlagSoftware != 0 {
			continue
		}
		out = append(out, dxgiAdapter{
			luid:      fmt.Sprintf("0x%08x_0x%08x", uint32(desc.LuidHigh), desc.LuidLow),
			name:      strings.TrimSpace(syscall.UTF16ToString(desc.Description[:])),
			dedicated: uint64(desc.DedicatedVideoMemory),
		})
	}
	return out
}

// comCall calls entry n of a COM object's function table. obj comes from
// Windows as a number; it is read as a pointer through its own address,
// which keeps the conversion within unsafe.Pointer's rules.
//
// Callers pass output buffers as uintptr(unsafe.Pointer(&x)). Like
// LazyProc.Call, the directive below moves such x to the heap and keeps
// it alive for the call; without it, x could stay on the stack, which Go
// may move while Windows writes to the old address.
//
//go:uintptrescapes
func comCall(obj uintptr, n int, args ...uintptr) uintptr {
	p := *(*unsafe.Pointer)(unsafe.Pointer(&obj))
	vtbl := *(*unsafe.Pointer)(p)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(n)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}
