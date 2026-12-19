//go:build windows

package hostlib

import (
	"fmt"
	"syscall"
	"unsafe"
)

// TextPatch replaces one string literal with another of the same byte length.
// Every occurrence in the image is written: a label that also appears in this
// app's embedded source (go:embed, "code as sample") must change in the code
// block too. The cap keeps a common word from rewriting the whole UI.
type TextPatch struct {
	Old string `json:"old"`
	New string `json:"new"`
}

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW   = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentProcess  = kernel32.NewProc("GetCurrentProcess")
	procVirtualQuery       = kernel32.NewProc("VirtualQuery")
	procVirtualProtect     = kernel32.NewProc("VirtualProtect")
	procReadProcessMemory  = kernel32.NewProc("ReadProcessMemory")
	procWriteProcessMemory = kernel32.NewProc("WriteProcessMemory")
)

const (
	memImage      = 0x01000000
	pageReadWrite = 0x04
	// maxPatchOccurrences bounds how many copies of one literal are rewritten.
	// It is a sanity limit against a runaway scan, not a semantic one: a
	// component-library gallery embeds every sample's source with go:embed, so
	// an ordinary button label such as "保存" or "删除" legitimately appears
	// 50+ times. Rewriting all of them is the correct meaning of "this literal
	// changed", and costs microseconds.
	maxPatchOccurrences = 4096
)

type memoryBasicInformation struct {
	BaseAddress       uintptr
	AllocationBase    uintptr
	AllocationProtect uint32
	PartitionID       uint16
	_                 uint16
	RegionSize        uintptr
	State             uint32
	Protect           uint32
	Type              uint32
}

// imageRegion returns the loaded image's base and size: the range where string
// literals live.
func imageRegion() (base, size uintptr, err error) {
	b, _, _ := procGetModuleHandleW.Call(0)
	if b == 0 {
		return 0, 0, fmt.Errorf("GetModuleHandle failed")
	}
	var mbi memoryBasicInformation
	for addr := b; ; {
		n, _, _ := procVirtualQuery.Call(addr, uintptr(unsafe.Pointer(&mbi)), unsafe.Sizeof(mbi))
		if n == 0 || mbi.Type != memImage || mbi.AllocationBase != b || mbi.RegionSize == 0 {
			break
		}
		size = addr + mbi.RegionSize - b
		addr += mbi.RegionSize
	}
	if size == 0 {
		return 0, 0, fmt.Errorf("cannot size the image")
	}
	return b, size, nil
}

// patchTextInProcess rewrites each patch's literal in this process's image and
// reports how many were applied. Reading and writing go through the process
// APIs, so no Go pointer ever aliases the image.
//
// Accepted behaviour: matches are raw byte substrings of the whole image, and
// the loaded image carries no literal boundaries (a Go string's length lives
// in code far away from its data), so a patch can land inside a longer
// literal — rewriting 确定→确认 also rewrites the tail of 未确定. That diverges
// from what a recompile of the same edit would do, but only for literals that
// contain each other, the length is preserved either way (so no pointer ever
// dangles), and the fallback stays available: a patch pair that must not
// touch substrings can be withdrawn and served by a recompile instead.
func patchTextInProcess(pairs []TextPatch) (int, error) {
	base, size, err := imageRegion()
	if err != nil {
		return 0, err
	}
	image := make([]byte, size)
	if err := readProcessMemory(base, image); err != nil {
		return 0, err
	}

	applied := 0
	for _, p := range pairs {
		old, fresh := []byte(p.Old), []byte(p.New)
		if len(old) == 0 || len(old) != len(fresh) {
			return applied, fmt.Errorf("%q: only same-length replacements are safe (%d vs %d bytes)", p.Old, len(old), len(fresh))
		}
		hits := 0
		for off := 0; ; {
			at := findBytes(image[off:], old)
			if at < 0 {
				break
			}
			at += off
			if hits >= maxPatchOccurrences {
				return applied, fmt.Errorf("%q: appears more than %d times; recompiling is the safe path", p.Old, maxPatchOccurrences)
			}
			if err := writeProcessMemory(base+uintptr(at), fresh); err != nil {
				return applied, err
			}
			copy(image[at:], fresh) // so the next search skips this one
			off = at + len(fresh)
			hits++
		}
		if hits == 0 {
			return applied, fmt.Errorf("%q: not found in the running image (the build predates it)", p.Old)
		}
		applied += hits
	}
	return applied, nil
}

func readProcessMemory(addr uintptr, buf []byte) error {
	proc, _, _ := procGetCurrentProcess.Call()
	var n uintptr
	ok, _, e := procReadProcessMemory.Call(proc, addr, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return fmt.Errorf("ReadProcessMemory: %v", e)
	}
	return nil
}

func writeProcessMemory(addr uintptr, data []byte) error {
	proc, _, _ := procGetCurrentProcess.Call()
	var oldProtect uint32
	ok, _, e := procVirtualProtect.Call(addr, uintptr(len(data)), pageReadWrite, uintptr(unsafe.Pointer(&oldProtect)))
	if ok == 0 {
		return fmt.Errorf("VirtualProtect: %v", e)
	}
	var n uintptr
	ok, _, e = procWriteProcessMemory.Call(proc, addr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&n)))
	procVirtualProtect.Call(addr, uintptr(len(data)), uintptr(oldProtect), uintptr(unsafe.Pointer(&oldProtect)))
	if ok == 0 {
		return fmt.Errorf("WriteProcessMemory: %v", e)
	}
	return nil
}

// findBytes returns the offset of the first occurrence of needle, or -1.
func findBytes(haystack, needle []byte) int {
	if len(needle) == 0 || len(haystack) < len(needle) {
		return -1
	}
	first := needle[0]
	for i := 0; i <= len(haystack)-len(needle); i++ {
		if haystack[i] != first {
			continue
		}
		match := true
		for j := 1; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
