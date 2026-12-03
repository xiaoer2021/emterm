//go:build windows

package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	inputUser32     = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows = inputUser32.NewProc("EnumWindows")
	procGetWinText  = inputUser32.NewProc("GetWindowTextW")
	procGetWinTID   = inputUser32.NewProc("GetWindowThreadProcessId")
	procIsVisible   = inputUser32.NewProc("IsWindowVisible")
	procGetKL       = inputUser32.NewProc("GetKeyboardLayout")
	procPostMessage = inputUser32.NewProc("PostMessageW")
)

var (
	inputHWND uintptr
	prevKL    windows.Handle
)

// 找到本进程的主窗口（用于切换输入法）
func mainWindowHandle() uintptr {
	if inputHWND != 0 {
		return inputHWND
	}
	pid := uint32(os.Getpid())
	var found uintptr
	cb := windows.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var wpid uint32
		procGetWinTID.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
		if wpid != pid {
			return 1
		}
		if v, _, _ := procIsVisible.Call(hwnd); v == 0 {
			return 1
		}
		var buf [128]uint16
		n, _, _ := procGetWinText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 128)
		if n > 0 {
			found = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	inputHWND = found
	return found
}

// SetEnglishInput 在终端获得/失去焦点时切换输入法：进入终端切英文，离开时还原。
func (a *App) SetEnglishInput(on bool) {
	hwnd := mainWindowHandle()
	if hwnd == 0 {
		return
	}
	if !on {
		if prevKL != 0 {
			procPostMessage.Call(hwnd, 0x0050, 0, uintptr(prevKL))
			prevKL = 0
		}
		return
	}
	if prevKL == 0 {
		tid, _, _ := procGetWinTID.Call(hwnd, 0)
		if h, _, _ := procGetKL.Call(tid); h != 0 {
			prevKL = windows.Handle(h)
		}
	}
	name, err := windows.UTF16PtrFromString("00000409")
	if err != nil {
		return
	}
	hkl, err := windows.LoadKeyboardLayout(name, windows.KLF_ACTIVATE)
	if err != nil {
		return
	}
	procPostMessage.Call(hwnd, 0x0050, 0, uintptr(hkl))
}
