package main

import (
	"context"
	"encoding/binary"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var indexKernel = syscall.NewLazyDLL("kernel32.dll")
var indexCreateEvent = indexKernel.NewProc("CreateEventW")
var indexResult = indexKernel.NewProc("GetOverlappedResult")

func watchDirectory(ctx context.Context, path string, notify func(string), status func(bool)) {
	for ctx.Err() == nil {
		watchOnce(ctx, path, notify, status)
		status(false)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}
func watchOnce(ctx context.Context, path string, notify func(string), status func(bool)) {
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return
	}
	h, e := syscall.CreateFile(p, syscall.FILE_LIST_DIRECTORY, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OVERLAPPED, 0)
	if e != nil {
		return
	}
	defer syscall.CloseHandle(h)
	event, _, _ := indexCreateEvent.Call(0, 0, 0, 0)
	if event == 0 {
		return
	}
	defer syscall.CloseHandle(syscall.Handle(event))
	// uint32 storage ensures DWORD alignment; 64 KiB is also supported by SMB.
	storage := make([]uint32, 16384)
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&storage[0])), 65536)
	active := false
	for ctx.Err() == nil {
		ov := syscall.Overlapped{HEvent: syscall.Handle(event)}
		var n uint32
		e = syscall.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), true, syscall.FILE_NOTIFY_CHANGE_FILE_NAME|syscall.FILE_NOTIFY_CHANGE_DIR_NAME|syscall.FILE_NOTIFY_CHANGE_SIZE|syscall.FILE_NOTIFY_CHANGE_LAST_WRITE, &n, &ov, 0)
		if e != nil && e != syscall.ERROR_IO_PENDING {
			if active {
				notify("")
			}
			return
		}
		status(true)
		active = true
		for {
			result, err := syscall.WaitForSingleObject(syscall.Handle(event), 250)
			if ctx.Err() != nil || err != nil {
				syscall.CancelIoEx(h, &ov)
				indexResult.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&n)), 1)
				return
			}
			if result == syscall.WAIT_OBJECT_0 {
				break
			}
		}
		ok, _, _ := indexResult.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)), uintptr(unsafe.Pointer(&n)), 0)
		if ok == 0 {
			notify("")
			return
		}
		if n == 0 {
			notify("")
			continue
		}
		for off := uint32(0); off+12 <= n; {
			next := binary.LittleEndian.Uint32(buf[off:])
			length := binary.LittleEndian.Uint32(buf[off+8:])
			if length%2 != 0 || length > n-off-12 {
				notify("")
				break
			}
			u := make([]uint16, length/2)
			for i := range u {
				u[i] = binary.LittleEndian.Uint16(buf[int(off)+12+i*2:])
			}
			notify(string(utf16.Decode(u)))
			if next == 0 {
				break
			}
			if next < 12 || next > n-off {
				notify("")
				break
			}
			off += next
		}
	}
}
