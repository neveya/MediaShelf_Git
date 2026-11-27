//go:build windows

package main

import (
	"errors"
	"net/http"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var folderPickerLock sync.Mutex
var chooseFolder = nativeChooseFolder

func (s *Server) pickFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	if !folderPickerLock.TryLock() {
		fail(w, 409, "이미 폴더 선택 창이 열려 있습니다. 서버 PC에서 확인하세요.")
		return
	}
	defer folderPickerLock.Unlock()
	path, err := chooseFolder()
	if err != nil {
		fail(w, 500, "폴더 선택 창을 열 수 없습니다. 경로를 직접 입력하세요.")
		return
	}
	jsonOut(w, map[string]any{"path": path, "cancelled": path == ""})
}

func nativeChooseFolder() (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := syscall.NewLazyDLL("ole32.dll")
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if int32(hr) < 0 {
		return "", errors.New("COM initialization failed")
	}
	defer ole.NewProc("CoUninitialize").Call()
	type browseInfo struct {
		Owner    uintptr
		Root     uintptr
		Display  *uint16
		Title    *uint16
		Flags    uint32
		Callback uintptr
		Param    uintptr
		Image    int32
	}
	display := make([]uint16, 260)
	// SHBrowseForFolder creates its own dialog. Mark it topmost as soon as it
	// has been initialized so a server launched in the tray cannot leave the
	// picker hidden behind the browser or another application window.
	callback := syscall.NewCallback(func(hwnd uintptr, message uint32, _, _ uintptr) uintptr {
		if message == 1 { // BFFM_INITIALIZED
			win("SetWindowPos", hwnd, ^uintptr(0), 0, 0, 0, 0, 0x43) // HWND_TOPMOST, no move/resize, show
			win("SetForegroundWindow", hwnd)
		}
		return 0
	})
	info := browseInfo{Display: &display[0], Title: wide("MediaShelf · 공유할 폴더를 선택하세요"), Flags: 0x1 | 0x40 | 0x200, Callback: callback}
	pidl, _, _ := shell32.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(info)
	runtime.KeepAlive(callback)
	if pidl == 0 {
		return "", nil
	}
	defer ole.NewProc("CoTaskMemFree").Call(pidl)
	path := make([]uint16, 32768)
	ok, _, _ := shell32.NewProc("SHGetPathFromIDListEx").Call(pidl, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)), 0)
	if ok == 0 {
		return "", errors.New("not a filesystem folder")
	}
	return syscall.UTF16ToString(path), nil
}
