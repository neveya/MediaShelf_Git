//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// This prompt runs before any HTTP listener, indexer, or browser is started.
func showTermsDialog(version, text string) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	var window, edit, check, accept, cancel uintptr
	accepted := false
	callback := syscall.NewCallback(func(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
		switch msg {
		case 0x111:
			switch wparam & 0xffff {
			case 101:
				win("EnableWindow", accept, win("SendMessageW", check, 0xF0, 0, 0))
			case 102:
				if win("SendMessageW", check, 0xF0, 0, 0) == 1 {
					accepted = true
					win("DestroyWindow", hwnd)
				}
			case 103:
				win("DestroyWindow", hwnd)
			}
			return 0
		case 0x10:
			win("DestroyWindow", hwnd)
			return 0
		case 2:
			win("PostQuitMessage", 0)
			return 0
		case 0x5:
			if edit != 0 {
				width, height := int(lparam&0xffff), int((lparam>>16)&0xffff)
				win("MoveWindow", edit, 16, 16, width-32, height-130, 1)
				win("MoveWindow", check, 16, height-104, width-32, 30, 1)
				win("MoveWindow", accept, width-340, height-58, 160, 38, 1)
				win("MoveWindow", cancel, width-170, height-58, 150, 38, 1)
			}
			return 0
		}
		return win("DefWindowProcW", hwnd, uintptr(msg), wparam, lparam)
	})
	name := wide("MediaShelfTerms112")
	icon := win("LoadIconW", instance, 101)
	cls := winClass{Size: uint32(unsafe.Sizeof(winClass{})), Proc: callback, Instance: instance, Icon: icon, SmallIcon: icon, Name: name, Background: 6}
	if win("RegisterClassExW", uintptr(unsafe.Pointer(&cls))) == 0 {
		return false, fmt.Errorf("이용 조건 창 등록 실패")
	}
	defer win("UnregisterClassW", name, instance)
	window = win("CreateWindowExW", 0, name, wp("MediaShelf · 이용 조건 v"+version+" — 동의해야 서버가 시작됩니다"), 0xCA0000, 100, 70, 850, 720, 0, 0, instance, 0)
	if window == 0 {
		return false, fmt.Errorf("이용 조건 창 생성 실패")
	}
	display := "원 제작·배포자: Nev\n개인·비상업적 사용 / 무단 개조 금지 / 제작자 표시 유지\n사용 안내 밖의 이용 등에 대한 책임 한계를 포함합니다.\n아래 전문을 읽고 동의하는 경우에만 체크한 뒤 시작하세요.\n\n" + strings.ReplaceAll(text, "\r\n", "\n")
	edit = win("CreateWindowExW", 0x200, wp("EDIT"), wp(strings.ReplaceAll(display, "\n", "\r\n")), 0x50300844, 16, 16, 800, 530, window, 0, instance, 0)
	check = win("CreateWindowExW", 0, wp("BUTTON"), wp("이용 조건 전문을 확인했으며 동의합니다 (v"+version+")"), 0x50010003, 16, 560, 800, 30, window, 101, instance, 0)
	accept = win("CreateWindowExW", 0, wp("BUTTON"), wp("동의하고 시작"), 0x50010000, 490, 610, 160, 38, window, 102, instance, 0)
	cancel = win("CreateWindowExW", 0, wp("BUTTON"), wp("동의하지 않고 종료"), 0x50010000, 660, 610, 150, 38, window, 103, instance, 0)
	if edit == 0 || check == 0 || accept == 0 || cancel == 0 {
		win("DestroyWindow", window)
		var m winMessage
		win("PeekMessageW", uintptr(unsafe.Pointer(&m)), 0, 0x12, 0x12, 1)
		return false, fmt.Errorf("이용 조건 컨트롤 생성 실패")
	}
	font, _, _ := syscall.NewLazyDLL("gdi32.dll").NewProc("GetStockObject").Call(17)
	for _, c := range []uintptr{edit, check, accept, cancel} {
		win("SendMessageW", c, 0x30, font, 1)
	}
	win("SendMessageW", edit, 0xC5, 1024*1024, 0)
	win("EnableWindow", accept, 0)
	// Consume SW_HIDE supplied by a background launcher, then show explicitly.
	win("ShowWindow", window, 0)
	win("ShowWindow", window, 5)
	win("SetForegroundWindow", window)
	win("SetFocus", edit)
	var m winMessage
	for {
		v := win("GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if v == 0 {
			break
		}
		if int32(v) == -1 {
			win("DestroyWindow", window)
			return false, fmt.Errorf("이용 조건 창 처리 실패")
		}
		if win("IsDialogMessageW", window, uintptr(unsafe.Pointer(&m))) == 0 {
			win("TranslateMessage", uintptr(unsafe.Pointer(&m)))
			win("DispatchMessageW", uintptr(unsafe.Pointer(&m)))
		}
	}
	return accepted, nil
}
