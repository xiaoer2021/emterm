//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winUser32              = windows.NewLazySystemDLL("user32.dll")
	procIsZoomed           = winUser32.NewProc("IsZoomed")
	procGetCursorPos       = winUser32.NewProc("GetCursorPos")
	procGetWindowRectWin   = winUser32.NewProc("GetWindowRect")
	procShowWindowWin      = winUser32.NewProc("ShowWindow")
	procSetWindowPosWin    = winUser32.NewProc("SetWindowPos")
	procReleaseCaptureWin  = winUser32.NewProc("ReleaseCapture")
	procPostMessageWndDrag = winUser32.NewProc("PostMessageW")
)

type winPoint struct{ X, Y int32 }
type winRect struct{ Left, Top, Right, Bottom int32 }

const (
	winSWRestore       = 9
	winWMNCLButtonDown = 0x00A1
	winHTCaption       = 2
	winSWPNoZOrder     = 0x0004
	winSWPNoActivate   = 0x0010
)

// StartWindowDrag 由前端标题栏拖动时调用：窗口最大化时先恢复成正常大小，
// 按鼠标位置映射新窗口左上角，再交给系统原生拖动。
func (a *App) StartWindowDrag() {
	hwnd := mainWindowHandle()
	if hwnd == 0 {
		return
	}
	if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
		var cur winPoint
		var maxRect winRect
		cpOK, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
		wrOK, _, _ := procGetWindowRectWin.Call(hwnd, uintptr(unsafe.Pointer(&maxRect)))
		if cpOK != 0 && wrOK != 0 {
			procShowWindowWin.Call(hwnd, winSWRestore)
			var normal winRect
			if nrOK, _, _ := procGetWindowRectWin.Call(hwnd, uintptr(unsafe.Pointer(&normal))); nrOK != 0 {
				nw := int(normal.Right - normal.Left)
				nh := int(normal.Bottom - normal.Top)
				mw := int(maxRect.Right - maxRect.Left)
				mh := int(maxRect.Bottom - maxRect.Top)
				if nw > 0 && nh > 0 && mw > 0 && mh > 0 {
					rx := float64(cur.X-maxRect.Left) / float64(mw)
					ry := float64(cur.Y-maxRect.Top) / float64(mh)
					nx := int(cur.X) - int(rx*float64(nw))
					ny := int(cur.Y) - int(ry*float64(nh))
					if ny < 0 {
						ny = 0
					}
					procSetWindowPosWin.Call(hwnd, 0, uintptr(nx), uintptr(ny),
						uintptr(nw), uintptr(nh), winSWPNoZOrder|winSWPNoActivate)
				}
			}
		}
	}
	procReleaseCaptureWin.Call()
	procPostMessageWndDrag.Call(hwnd, winWMNCLButtonDown, winHTCaption, 0)
}
