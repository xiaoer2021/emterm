package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 在临时目录里造一个旧版本的 WebView2 数据目录（带 localStorage）。
// 在临时目录里造一个旧版本的 WebView2 数据目录。aiKeys 是里面 AI 会话历史的条数。
func mkLegacyWebView(t *testing.T, appData, name string, aiKeys ...string) string {
	t.Helper()
	dir := filepath.Join(appData, name, "EBWebView", "Default", "Local Storage", "leveldb")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("_http://wails.localhost\x00\x01emterm.openTabs")
	for _, id := range aiKeys {
		body = append(body, []byte("\x00\x01emterm.ai.history."+id)...)
	}
	if err := os.WriteFile(filepath.Join(dir, "000003.log"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(appData, name)
}

const (
	uuidA = "11111111-2222-3333-4444-555555555555"
	uuidB = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uuidC = "01234567-89ab-cdef-0123-456789abcdef"
)

func TestLegacyWebViewDirsOnlyMatchesOurNames(t *testing.T) {
	appData := t.TempDir()
	for _, n := range []string{"emterm.exe", "emterm-v0.4.14-windows-amd64.exe", "emterm-v0.3.0-test-gui.exe", "lightterm.exe", "sshterm.exe", "EmTerm", "ToDesk", "ollama app.exe"} {
		mkLegacyWebView(t, appData, n, uuidA)
	}
	got := legacyWebViewDirs(appData)
	want := map[string]bool{
		"emterm.exe": false, "emterm-v0.4.14-windows-amd64.exe": false,
		"emterm-v0.3.0-test-gui.exe": false, "lightterm.exe": false, "sshterm.exe": false,
	}
	for _, d := range got {
		n := filepath.Base(d)
		if _, ok := want[n]; !ok {
			t.Fatalf("不该匹配的目录: %s", n)
		}
		want[n] = true
	}
	for n, ok := range want {
		if !ok {
			t.Fatalf("漏掉了旧数据目录: %s", n)
		}
	}
}

func TestIsLegacyWebViewName(t *testing.T) {
	yes := []string{"emterm.exe", "EmTerm.exe", "EMTERM.EXE", "emterm-v0.2.5-windows-amd64.exe", "emterm-0.3.0-test-gui.exe", "lightterm.exe", "sshterm.exe"}
	no := []string{"EmTerm", "emterm", "WebView", "todesk", "ollama app.exe", "emtermx", "myemterm.exe", "emterm.exe.bak", "emterm-v", "emterm-"}
	for _, n := range yes {
		if !isLegacyWebViewName(n) {
			t.Errorf("%q 应识别为旧数据目录", n)
		}
	}
	for _, n := range no {
		if isLegacyWebViewName(n) {
			t.Errorf("%q 不该识别为旧数据目录", n)
		}
	}
}

// 迁移来源：优先 AI 历史最多的旧目录；一样多再取最近修改的。
// 不能单纯按修改时间——用户可能最后开的是一个几乎没用过的旧版本，它最新但没内容。
func TestMigrateWebViewDataPrefersMostAIHistory(t *testing.T) {
	appData := t.TempDir()
	// 「最近」目录只有 1 条历史，另一个有 3 条
	recent := mkLegacyWebView(t, appData, "emterm.exe", uuidA)
	rich := mkLegacyWebView(t, appData, "emterm-v0.2.3-windows-amd64.exe", uuidA, uuidB, uuidC)
	setDirTime(t, recent, timeNow())
	setDirTime(t, rich, timeOld())

	src, err := migrateWebViewData(appData)
	if err != nil {
		t.Fatalf("migrateWebViewData: %v", err)
	}
	if src != rich {
		t.Fatalf("应迁移 AI 历史最多的目录，got %q", src)
	}
	dst := filepath.Join(appData, "EmTerm", webviewDirName, "EBWebView", "Default", "Local Storage", "leveldb", "000003.log")
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("迁移后应能读到数据: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("迁移后的文件是空的")
	}
	// 旧目录原样保留
	if _, err := os.Stat(filepath.Join(recent, "EBWebView")); err != nil {
		t.Fatalf("旧目录应保留: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rich, "EBWebView")); err != nil {
		t.Fatalf("来源目录应保留: %v", err)
	}
}

// 历史条数一样多时，取最近修改的那个。
func TestMigrateWebViewDataTieBreaksByModTime(t *testing.T) {
	appData := t.TempDir()
	older := mkLegacyWebView(t, appData, "emterm-v0.2.3-windows-amd64.exe", uuidA)
	newer := mkLegacyWebView(t, appData, "emterm.exe", uuidB)
	setDirTime(t, older, timeOld())
	setDirTime(t, newer, timeNow())

	src, err := migrateWebViewData(appData)
	if err != nil {
		t.Fatalf("migrateWebViewData: %v", err)
	}
	if src != newer {
		t.Fatalf("条数相同时应取最近的目录，got %q", src)
	}
}

// 被截断的键名残片不能算成一条历史。
func TestCountAIHistoryKeysIgnoresTruncated(t *testing.T) {
	appData := t.TempDir()
	dir := mkLegacyWebView(t, appData, "emterm.exe")
	lv := filepath.Join(dir, "EBWebView", "Default", "Local Storage", "leveldb")
	body := []byte("emterm.ai.history." + uuidA + "\x00junk emterm.ai.history.5 emterm.ai.history.not-a-uuid emterm.ai.history." + uuidB)
	if err := os.WriteFile(filepath.Join(lv, "000003.log"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := countAIHistoryKeys(lv); got != 2 {
		t.Fatalf("countAIHistoryKeys = %d, want 2", got)
	}
}

func setDirTime(t *testing.T, dir string, ts time.Time) {
	t.Helper()
	if err := os.Chtimes(filepath.Join(dir, "EBWebView", "Default", "Local Storage", "leveldb"), ts, ts); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateWebViewDataSkipsWhenTargetHasData(t *testing.T) {
	appData := t.TempDir()
	mkLegacyWebView(t, appData, "emterm.exe", uuidA)
	mkLegacyWebView(t, filepath.Join(appData, "EmTerm"), webviewDirName)

	src, err := migrateWebViewData(appData)
	if err != nil {
		t.Fatalf("migrateWebViewData: %v", err)
	}
	if src != "" {
		t.Fatalf("固定目录已有数据时不应迁移，got %q", src)
	}
}

func TestMigrateWebViewDataNoLegacy(t *testing.T) {
	appData := t.TempDir()
	src, err := migrateWebViewData(appData)
	if err != nil || src != "" {
		t.Fatalf("没有旧目录时应静默返回: src=%q err=%v", src, err)
	}
}

func timeNow() time.Time { return time.Now() }

func timeOld() time.Time { return time.Now().Add(-48 * time.Hour) }
