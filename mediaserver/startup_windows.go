package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const startupRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`

var readStartupEntry = registryStartupRead
var writeStartupEntry = registryStartupWrite

func startupIdentity(exe, data string) (string, string) {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(data))))
	name := "MediaShelf-" + hex.EncodeToString(sum[:8])
	return name, syscall.EscapeArg(exe) + " --data " + syscall.EscapeArg(data) + " --no-browser"
}
func (s *Server) startupSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" {
		fail(w, 405, "GET / POST required")
		return
	}
	exe, err := os.Executable()
	if err != nil {
		fail(w, 500, "실행 파일 경로 확인 실패")
		return
	}
	data, err := filepath.Abs(filepath.Dir(s.configPath))
	if err != nil {
		fail(w, 500, "설정 폴더 경로 확인 실패")
		return
	}
	name, command := startupIdentity(exe, data)
	if r.Method == "POST" {
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&input) != nil || input.Enabled == nil {
			fail(w, 400, "자동 실행 사용 여부를 지정하세요.")
			return
		}
		if err = writeStartupEntry(name, command, *input.Enabled); err != nil {
			fail(w, 500, "Windows 자동 실행 등록 변경 실패: "+err.Error())
			return
		}
	}
	value, err := readStartupEntry(name)
	if err != nil {
		fail(w, 500, "Windows 자동 실행 확인 실패: "+err.Error())
		return
	}
	jsonOut(w, map[string]any{"enabled": value != "", "needsUpdate": value != "" && value != command, "executable": exe, "dataPath": data})
}
func registryStartupRead(name string) (string, error) {
	var key syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, wide(startupRunKey), 0, syscall.KEY_QUERY_VALUE, &key)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer syscall.RegCloseKey(key)
	buffer := make([]uint16, 32768)
	size := uint32(len(buffer) * 2)
	var typ uint32
	err = syscall.RegQueryValueEx(key, wide(name), nil, &typ, (*byte)(unsafe.Pointer(&buffer[0])), &size)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if typ != syscall.REG_SZ {
		return "", errors.New("등록 값 형식 오류")
	}
	return syscall.UTF16ToString(buffer), nil
}
func registryStartupWrite(name, command string, enabled bool) error {
	dll := syscall.NewLazyDLL("advapi32.dll")
	var key syscall.Handle
	code, _, _ := dll.NewProc("RegCreateKeyExW").Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(wide(startupRunKey))), 0, 0, 0, syscall.KEY_SET_VALUE, 0, uintptr(unsafe.Pointer(&key)), 0)
	if code != 0 {
		return syscall.Errno(code)
	}
	defer syscall.RegCloseKey(key)
	if !enabled {
		code, _, _ = dll.NewProc("RegDeleteValueW").Call(uintptr(key), uintptr(unsafe.Pointer(wide(name))))
		if code == 0 || code == uintptr(syscall.ERROR_FILE_NOT_FOUND) {
			return nil
		}
		return syscall.Errno(code)
	}
	value, err := syscall.UTF16FromString(command)
	if err != nil {
		return err
	}
	code, _, _ = dll.NewProc("RegSetValueExW").Call(uintptr(key), uintptr(unsafe.Pointer(wide(name))), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)*2))
	if code != 0 {
		return syscall.Errno(code)
	}
	return nil
}
func listenFailure(label string, port int, err error) string {
	if errors.Is(err, syscall.Errno(10048)) {
		return fmt.Sprintf("%s 포트 %d를 이미 다른 프로그램이 사용 중입니다.\n\nMediaShelf가 트레이에서 실행 중인지 확인하세요. 이미 실행 중이면 트레이의 열기를 사용하고, 새 버전 실행 전에는 기존 서버를 종료하세요.\n다른 프로그램이 사용한다면 MediaShelf의 프로그램 · 설정에서 포트를 변경하세요.\n\n원인: %v", label, port, err)
	}
	return fmt.Sprintf("%s 포트 %d를 열 수 없습니다: %v", label, port, err)
}
