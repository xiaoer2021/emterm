//go:build windows

package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// WebView2 运行时（Evergreen）的客户端 ID
const webview2ClientID = `{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`

const webview2SetupURL = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"

// webView2Installed 读注册表判断运行时是否已安装。
func webView2Installed() bool {
	keys := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + webview2ClientID},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webview2ClientID},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webview2ClientID},
	}
	for _, k := range keys {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := key.GetStringValue("pv")
		key.Close()
		if err == nil && v != "" && v != "0.0.0.0" {
			return true
		}
	}
	return false
}

// ensureWebView2 启动前检查运行时，缺了就弹窗带进度条自动安装。
func ensureWebView2() bool {
	if os.Getenv("EMTERM_SETUP_PREVIEW") == "1" {
		// 调试用：只看安装窗，不真的安装
		return runSetupWindow()
	}
	if webView2Installed() {
		return true
	}
	if runSetupWindow() && webView2Installed() {
		return true
	}
	return false
}

/* ---------------- 简易 Win32 安装窗（带进度条） ---------------- */

var (
	wvUser32 = windows.NewLazySystemDLL("user32.dll")
	wvGdi32  = windows.NewLazySystemDLL("gdi32.dll")
	wvComctl = windows.NewLazySystemDLL("comctl32.dll")
	wvKernel = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW   = wvUser32.NewProc("RegisterClassExW")
	procCreateWindowExW    = wvUser32.NewProc("CreateWindowExW")
	procDefWindowProcW     = wvUser32.NewProc("DefWindowProcW")
	procShowWindow         = wvUser32.NewProc("ShowWindow")
	procUpdateWindow       = wvUser32.NewProc("UpdateWindow")
	procGetMessageW        = wvUser32.NewProc("GetMessageW")
	procTranslateMessage   = wvUser32.NewProc("TranslateMessage")
	procDispatchMessageW   = wvUser32.NewProc("DispatchMessageW")
	procPostMessageW       = wvUser32.NewProc("PostMessageW")
	procSendMessageW       = wvUser32.NewProc("SendMessageW")
	procGetSystemMetrics   = wvUser32.NewProc("GetSystemMetrics")
	procDestroyWindow      = wvUser32.NewProc("DestroyWindow")
	procPostQuitMessage    = wvUser32.NewProc("PostQuitMessage")
	procGetDC              = wvUser32.NewProc("GetDC")
	procReleaseDC          = wvUser32.NewProc("ReleaseDC")
	procFillRect           = wvUser32.NewProc("FillRect")
	procDrawTextW          = wvUser32.NewProc("DrawTextW")
	procBeginPaint         = wvUser32.NewProc("BeginPaint")
	procEndPaint           = wvUser32.NewProc("EndPaint")
	procGetClientRect      = wvUser32.NewProc("GetClientRect")
	procInvalidateRect     = wvUser32.NewProc("InvalidateRect")
	procCreateCompatibleDC = wvGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatBitmap = wvGdi32.NewProc("CreateCompatibleBitmap")
	procBitBlt             = wvGdi32.NewProc("BitBlt")
	procDeleteDC           = wvGdi32.NewProc("DeleteDC")
	procGetStockObject     = wvGdi32.NewProc("GetStockObject")
	procInitCommonControls = wvComctl.NewProc("InitCommonControlsEx")
	procCreateSolidBrush   = wvGdi32.NewProc("CreateSolidBrush")
	procDeleteObject       = wvGdi32.NewProc("DeleteObject")
	procSetBkMode          = wvGdi32.NewProc("SetBkMode")
	procSetTextColor       = wvGdi32.NewProc("SetTextColor")
	procCreateFontW        = wvGdi32.NewProc("CreateFontW")
	procSelectObject       = wvGdi32.NewProc("SelectObject")
	procGetModuleHandleW   = wvKernel.NewProc("GetModuleHandleW")
)

const (
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	wmPaint       = 0x000F
	wmEraseBg     = 0x0014
	wmAppProgress = 0x8001
	wmAppStatus   = 0x8002
	wmAppFinish   = 0x8003
	pbmSetPos     = 0x0402
	pbmSetRange   = 0x0401
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type msgT struct {
	hwnd    windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

type rectT struct{ left, top, right, bottom int32 }

// paintStruct 对应 Win32 PAINTSTRUCT
type paintStruct struct {
	hdc        uintptr
	fErase     int32
	_          int32
	rcPaint    rectT
	fRestore   int32
	fIncUpdate int32
	reserved   [32]byte
}

var (
	setupHWND   windows.HWND
	setupPct    atomic.Int32
	setupStatus atomic.Value // string
	setupOK     atomic.Bool
	// 窗口类名必须一直活着（注册时传的是指针）
	wndClassName []uint16
)

func postStatus(s string) {
	setupStatus.Store(s)
	if setupHWND != 0 {
		procPostMessageW.Call(uintptr(setupHWND), wmAppStatus, 0, 0)
	}
}

func postProgress(p int) {
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	setupPct.Store(int32(p))
	if setupHWND != 0 {
		procPostMessageW.Call(uintptr(setupHWND), wmAppStatus, 0, 0)
	}
}

func runSetupWindow() bool {
	// 窗口和消息循环必须绑在同一个 OS 线程上
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	setupOK.Store(false)
	setupStatus.Store("正在准备安装 Microsoft WebView2 运行时…")

	hInst, _, _ := procGetModuleHandleW.Call(0)
	wndClassName = windows.StringToUTF16("EmTermSetupWnd")
	title := windows.StringToUTF16("EmTerm · 安装必备组件")

	wc := wndClassExW{
		style:         0x0003,
		lpfnWndProc:   windows.NewCallback(setupWndProc),
		hInstance:     windows.Handle(hInst),
		lpszClassName: &wndClassName[0],
	}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	const (
		wsCaption  = 0x00C00000
		wsSysMenu  = 0x00080000
		wsMinimize = 0x00020000
		wsVisible  = 0x10000000
	)
	w, h := 520, 200
	sw, _, _ := procGetSystemMetrics.Call(0)
	sh, _, _ := procGetSystemMetrics.Call(1)
	x := (int(sw) - w) / 2
	y := (int(sh) - h) / 2

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(&wndClassName[0])),
		uintptr(unsafe.Pointer(&title[0])),
		wsCaption|wsSysMenu|wsMinimize|wsVisible,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, hInst, 0,
	)
	runtime.KeepAlive(wndClassName)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return false
	}
	setupHWND = windows.HWND(hwnd)
	procShowWindow.Call(hwnd, 5)
	procUpdateWindow.Call(hwnd)

	go func() {
		if os.Getenv("EMTERM_SETUP_PREVIEW") == "1" {
			postStatus("正在下载安装程序（约 1.8 MB）…")
			for i := 0; i <= 100; i += 4 {
				postProgress(i)
				time.Sleep(120 * time.Millisecond)
			}
			setupOK.Store(true)
			postStatus("安装完成，正在启动 EmTerm…")
			time.Sleep(600 * time.Millisecond)
			procPostMessageW.Call(uintptr(setupHWND), wmAppFinish, 0, 0)
			return
		}
		ok := installWebView2()
		setupOK.Store(ok)
		if ok {
			postStatus("安装完成，正在启动 EmTerm…")
			postProgress(100)
			time.Sleep(700 * time.Millisecond)
		}
		procPostMessageW.Call(uintptr(setupHWND), wmAppFinish, 0, 0)
	}()

	var msg msgT
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	setupHWND = 0
	setupPct.Store(0)
	return setupOK.Load()
}

func setupWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case 0x0001: // WM_CREATE
		return 0

	case wmAppStatus, wmAppProgress:
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case wmAppFinish:
		if setupOK.Load() {
			procDestroyWindow.Call(hwnd)
		} else {
			postStatus("自动安装失败：请联网后重试，或手动安装 WebView2 运行时（developer.microsoft.com/microsoft-edge/webview2）后重新打开 EmTerm。")
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmPaint:
		paintSetup(hwnd)
		return 0

	case wmEraseBg:
		return 1

	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0

	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

// paintSetup 双缓冲绘制：先画到内存位图，再一次性 BitBlt 到窗口，避免闪烁
func paintSetup(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var rc rectT
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w := rc.right - rc.left
	h := rc.bottom - rc.top
	if w <= 0 || h <= 0 {
		return
	}

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	memBmp, _, _ := procCreateCompatBitmap.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, memBmp)

	drawSetup(memDC, w, h)

	const srcCopy = 0x00CC0020
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)

	procSelectObject.Call(memDC, oldBmp)
	procDeleteObject.Call(memBmp)
	procDeleteDC.Call(memDC)
}

func drawSetup(hdc uintptr, w, h int32) {
	// 背景
	all := rectT{0, 0, w, h}
	bg, _, _ := procCreateSolidBrush.Call(0x00201E1A)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&all)), bg)
	procDeleteObject.Call(bg)

	procSetBkMode.Call(hdc, 1)

	font, _, _ := procGetStockObject.Call(17) // DEFAULT_GUI_FONT
	old, _, _ := procSelectObject.Call(hdc, font)
	defer procSelectObject.Call(hdc, old)

	drawText(hdc, "EmTerm 需要 Microsoft WebView2 运行时", 24, 20, int(w-48), 26, 0x00F5F3F2)
	s, _ := setupStatus.Load().(string)
	drawText(hdc, s, 24, 56, int(w-48), 24, 0x00B8BEB6)

	barLeft, barRight := int32(24), w-24
	barTop, barBottom := int32(104), int32(122)

	b1, _, _ := procCreateSolidBrush.Call(0x00312C28)
	bgBar := rectT{barLeft, barTop, barRight, barBottom}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&bgBar)), b1)
	procDeleteObject.Call(b1)

	pct := int(setupPct.Load())
	if pct > 0 {
		fw := int32((barRight - barLeft) * int32(pct) / 100)
		if fw > 0 {
			fgBar := rectT{barLeft, barTop, barLeft + fw, barBottom}
			b2, _, _ := procCreateSolidBrush.Call(0x00EB6F2F)
			procFillRect.Call(hdc, uintptr(unsafe.Pointer(&fgBar)), b2)
			procDeleteObject.Call(b2)
		}
	}

	frame, _, _ := procCreateSolidBrush.Call(0x00403833)
	edges := []rectT{
		{barLeft, barTop, barRight, barTop + 1},
		{barLeft, barBottom - 1, barRight, barBottom},
		{barLeft, barTop, barLeft + 1, barBottom},
		{barRight - 1, barTop, barRight, barBottom},
	}
	for i := range edges {
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&edges[i])), frame)
	}
	procDeleteObject.Call(frame)
}

func drawText(hdc uintptr, s string, x, y, w, h int, color uintptr) {
	if s == "" {
		return
	}
	procSetTextColor.Call(hdc, color)
	buf := windows.StringToUTF16(s)
	r := rectT{int32(x), int32(y), int32(x + w), int32(y + h)}
	const dtLeft = 0x0000
	const dtVCenter = 0x0004
	const dtSingleLine = 0x0020
	procDrawTextW.Call(
		hdc,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)-1),
		uintptr(unsafe.Pointer(&r)),
		dtLeft|dtVCenter|dtSingleLine,
	)
	runtime.KeepAlive(buf)
}

/* ---------------- 下载 + 安装 ---------------- */

func installWebView2() bool {
	dir := os.TempDir()
	setup := filepath.Join(dir, "MicrosoftEdgeWebview2Setup.exe")

	// 同目录放了离线安装包就直接用
	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), "MicrosoftEdgeWebview2Setup.exe")
		if st, err := os.Stat(local); err == nil && st.Size() > 100_000 {
			setup = local
		}
	}

	if !sizeOK(setup) {
		postStatus("正在下载安装程序（约 1.8 MB）…")
		if err := downloadFile(webview2SetupURL, setup); err != nil {
			postStatus("下载失败：请检查网络后重试，或手动安装 WebView2 运行时。")
			return false
		}
	}

	postStatus("正在安装 WebView2 运行时，请稍候…")
	postProgress(100)

	cmd := exec.Command(setup, "/silent", "/install")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()

	for i := 0; i < 40; i++ {
		if webView2Installed() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func sizeOK(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 100_000
}

func downloadFile(url, dest string) error {
	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()

	total := resp.ContentLength
	var done int64
	buf := make([]byte, 64*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if total > 0 {
				postProgress(int(done * 100 / total))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}
