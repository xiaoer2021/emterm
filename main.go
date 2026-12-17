package main

import (
	"context"
	"embed"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// 更新收尾：新下载的 exe 自己被唤起时只做「等旧进程退出 → 覆盖 → 启动新版」，不开窗口
	if len(os.Args) >= 4 && os.Args[1] == "--apply-update" {
		runSelfUpdate(os.Args[2], os.Args[3])
		return
	}

	// 清掉上次更新留下的临时文件
	cleanupUpdateLeftovers()

	// 先确认 WebView2 运行时在，缺了就弹窗带进度条自动安装
	if !ensureWebView2() {
		return
	}

	app := NewApp()
	if len(os.Args) > 1 {
		app.autoConnect = os.Args[1]
	}

	// WebView2 数据目录固定下来，换 exe 文件名 / 升级版本后 AI 历史、命令历史、界面设置还在
	webviewDir, werr := webviewDataDir()
	if werr != nil {
		println("Error: 无法创建数据目录:", werr.Error())
		return
	}
	if migrated, merr := migrateWebViewData(appDataDir()); merr != nil {
		println("Warning:", merr.Error())
	} else if migrated != "" {
		app.migratedFrom = migrated
	}

	err := wails.Run(&options.App{
		Title:     "EmTerm",
		Width:     1280,
		Height:    820,
		MinWidth:  780,
		MinHeight: 480,
		Frameless: true,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		// 允许把文件从资源管理器拖进窗口（终端面板会把真实路径交给前端，直接上传）
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop: true,
		},
		BackgroundColour: &options.RGBA{R: 18, G: 20, B: 24, A: 255},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		// 已经下好更新时，用户直接关窗口就升级，不用再找按钮点
		OnBeforeClose: func(context.Context) bool { return app.beforeClose() },
		Bind: []interface{}{
			app,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			Theme:                windows.Dark,
			WebviewUserDataPath:  webviewDir,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
