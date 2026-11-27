//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var user32 = syscall.NewLazyDLL("user32.dll")
var shell32 = syscall.NewLazyDLL("shell32.dll")
var kernel32 = syscall.NewLazyDLL("kernel32.dll")

func nativeCall(proc *syscall.LazyProc, args ...any) uintptr {
	values := make([]uintptr, len(args))
	for i, v := range args {
		switch n := v.(type) {
		case uintptr:
			values[i] = n
		case int:
			values[i] = uintptr(n)
		case uint32:
			values[i] = uintptr(n)
		case *uint16:
			values[i] = uintptr(unsafe.Pointer(n))
		default:
			panic("invalid Windows argument")
		}
	}
	result, _, _ := proc.Call(values...)
	runtime.KeepAlive(args)
	return result
}
func win(name string, args ...any) uintptr { return nativeCall(user32.NewProc(name), args...) }
func wide(s string) *uint16                { p, _ := syscall.UTF16PtrFromString(s); return p }
func wp(s string) *uint16                  { return wide(s) }
func openBrowser(url string) {
	nativeCall(shell32.NewProc("ShellExecuteW"), 0, wp("open"), wp(url), 0, 0, 1)
}
func startupError(message string) {
	log.Print(message)
	win("MessageBoxW", 0, wp(message), wp("MediaShelf · 시작 오류"), 0x10)
}
func ensureConsole() {
	kernel32.NewProc("AllocConsole").Call()
	f, e := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if e == nil {
		os.Stdout = f
		os.Stderr = f
		log.SetOutput(f)
	}
}
func loadIcon(path string) uintptr { return win("LoadImageW", 0, wp(path), 1, 32, 32, 0x10) }
func validIcon(path string) bool {
	icon := loadIcon(path)
	if icon == 0 {
		return false
	}
	win("DestroyIcon", icon)
	return true
}

var logState struct {
	sync.Mutex
	text string
}

func captureLog() {
	r, w, e := os.Pipe()
	if e != nil {
		return
	}
	os.Stdout = w
	os.Stderr = w
	log.SetOutput(w)
	go func() {
		defer r.Close()
		buf := make([]byte, 4096)
		for {
			n, e := r.Read(buf)
			if n > 0 {
				logState.Lock()
				logState.text += string(buf[:n])
				if len(logState.text) > 256<<10 {
					logState.text = logState.text[len(logState.text)-(256<<10):]
				}
				logState.Unlock()
			}
			if e != nil {
				return
			}
		}
	}()
}
func logText() string {
	logState.Lock()
	defer logState.Unlock()
	return strings.ReplaceAll(logState.text, "\n", "\r\n")
}

type winPoint struct{ X, Y int32 }
type winMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          winPoint
	Private        uint32
}
type winClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}
type notifyIcon struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}

// Own native read-only log window. Closing it hides it; only the confirmed
// tray Exit command terminates the server. No shell process or dependency.
func runTray(adminURL, iconPath, initialPassword string, showInitialLog bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	icon := uintptr(0)
	custom := false
	if iconPath != "" {
		icon = loadIcon(iconPath)
		custom = icon != 0
		if icon == 0 {
			log.Print("지정한 아이콘을 읽지 못해 기본 아이콘을 사용합니다.")
		}
	}
	if icon == 0 {
		icon = win("LoadIconW", instance, 101)
	}
	if icon == 0 {
		icon = win("LoadIconW", 0, 32512)
	}
	if custom {
		defer win("DestroyIcon", icon)
	}
	taskbar := win("RegisterWindowMessageW", wp("TaskbarCreated"))
	var trayWindow, logWindow, edit uintptr
	var tray notifyIcon
	var lastLog string
	refresh := func() {
		text := logText()
		if text != lastLog && edit != 0 {
			lastLog = text
			win("SetWindowTextW", edit, wp(text))
			win("SendMessageW", edit, 0xB1, uintptr(len(syscall.StringToUTF16(text))-1), uintptr(len(syscall.StringToUTF16(text))-1))
			win("SendMessageW", edit, 0xB7, 0, 0)
		}
	}
	showLog := func() { refresh(); win("ShowWindow", logWindow, 5); win("SetForegroundWindow", logWindow) }
	commandAction := func(command uintptr) {
		switch command {
		case 1:
			openBrowser(adminURL)
		case 2:
			showLog()
		case 3:
			if win("MessageBoxW", logWindow, wp("서버를 종료하시겠습니까?"), wp("MediaShelf"), 0x124) == 6 {
				win("DestroyWindow", trayWindow)
			}
		}
	}
	addTray := func() bool {
		r, _, _ := shell32.NewProc("Shell_NotifyIconW").Call(0, uintptr(unsafe.Pointer(&tray)))
		return r != 0
	}
	callback := syscall.NewCallback(func(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
		if msg == uint32(taskbar) && hwnd == trayWindow {
			addTray()
			return 0
		}
		switch msg {
		case 0x111:
			commandAction(wparam & 0xffff)
			return 0
		case 0x8001:
			if lparam == 0x203 {
				openBrowser(adminURL)
			}
			if lparam == 0x205 || lparam == 0x7B {
				menu := win("CreatePopupMenu")
				win("AppendMenuW", menu, 0, 1, wp("열기"))
				win("AppendMenuW", menu, 0, 2, wp("CMD"))
				win("AppendMenuW", menu, 0, 3, wp("종료"))
				var point winPoint
				win("GetCursorPos", uintptr(unsafe.Pointer(&point)))
				win("SetForegroundWindow", hwnd)
				command := win("TrackPopupMenu", menu, 0x102, uintptr(point.X), uintptr(point.Y), 0, hwnd, 0)
				win("DestroyMenu", menu)
				win("PostMessageW", hwnd, 0, 0, 0)
				commandAction(command)
			}
			return 0
		case 0x10: // Closing log window must not close the server.
			if hwnd == logWindow {
				win("ShowWindow", hwnd, 0)
				return 0
			}
		case 0x5:
			if hwnd == logWindow && edit != 0 {
				win("MoveWindow", edit, 0, 0, lparam&0xffff, (lparam>>16)&0xffff, 1)
				return 0
			}
		case 0x113:
			if hwnd == logWindow && win("IsWindowVisible", logWindow) != 0 {
				refresh()
			}
			return 0
		case 2:
			if hwnd == trayWindow {
				shell32.NewProc("Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&tray)))
				win("PostQuitMessage", 0)
			}
			return 0
		}
		return win("DefWindowProcW", hwnd, uintptr(msg), wparam, lparam)
	})
	className := wide("MediaShelfTray110")
	cls := winClass{Size: uint32(unsafe.Sizeof(winClass{})), Proc: callback, Instance: instance, Icon: icon, SmallIcon: icon, Name: className, Background: 6}
	if win("RegisterClassExW", uintptr(unsafe.Pointer(&cls))) == 0 {
		return fmt.Errorf("트레이 윈도우 등록 실패")
	}
	defer win("UnregisterClassW", uintptr(unsafe.Pointer(className)), instance)
	trayWindow = win("CreateWindowExW", 0, uintptr(unsafe.Pointer(className)), wp("MediaShelf"), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if trayWindow == 0 {
		return fmt.Errorf("트레이 윈도우 생성 실패")
	}
	logWindow = win("CreateWindowExW", 0, uintptr(unsafe.Pointer(className)), wp("MediaShelf CMD · 서버 로그 (닫아도 서버는 계속 실행)"), 0xCF0000, 100, 100, 820, 540, 0, 0, instance, 0)
	if logWindow == 0 {
		win("DestroyWindow", trayWindow)
		return fmt.Errorf("로그 창 생성 실패")
	}
	defer win("DestroyWindow", logWindow)
	win("ShowWindow", logWindow, 0) // Consume launcher startup visibility before explicit user opens.
	logMenu := win("CreateMenu")
	win("AppendMenuW", logMenu, 0, 1, wp("열기"))
	win("AppendMenuW", logMenu, 0, 2, wp("CMD"))
	win("AppendMenuW", logMenu, 0, 3, wp("종료"))
	win("SetMenu", logWindow, logMenu)
	edit = win("CreateWindowExW", 0, wp("EDIT"), wp(""), 0x503018C4, 0, 0, 800, 500, logWindow, 0, instance, 0)
	win("SendMessageW", edit, 0xC5, 1024*1024, 0)
	font, _, _ := syscall.NewLazyDLL("gdi32.dll").NewProc("GetStockObject").Call(17)
	win("SendMessageW", edit, 0x30, font, 1)
	win("SetTimer", logWindow, 1, 1000, 0)
	tray = notifyIcon{Size: uint32(unsafe.Sizeof(notifyIcon{})), Window: trayWindow, ID: 1, Flags: 7, Callback: 0x8001, Icon: icon}
	copy(tray.Tip[:], syscall.StringToUTF16("MediaShelf · 더블 클릭: 관리 화면 / 우클릭: 메뉴"))
	if !addTray() {
		win("DestroyWindow", trayWindow)
		return fmt.Errorf("알림 영역 아이콘 등록 실패. --console 옵션으로 실행할 수 있습니다.")
	}
	log.Print("트레이 실행 중 · CMD 메뉴는 읽기 전용 로그 창입니다. 로그 창을 닫아도 서버는 유지됩니다.")
	if initialPassword != "" {
		win("MessageBoxW", trayWindow, wp("최초 접속 비밀번호: "+initialPassword+"\n\n트레이 우클릭 → CMD 로그 창에서도 확인할 수 있습니다.\n로그인 후 설정에서 비밀번호를 변경하세요."), wp("MediaShelf · 접속 비밀번호"), 0x40)
	}
	if showInitialLog {
		showLog()
	}
	var message winMessage
	for {
		result := win("GetMessageW", uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if result == 0 {
			break
		}
		if int32(result) == -1 {
			return fmt.Errorf("트레이 메시지 처리 오류")
		}
		win("TranslateMessage", uintptr(unsafe.Pointer(&message)))
		win("DispatchMessageW", uintptr(unsafe.Pointer(&message)))
	}
	return nil
}
