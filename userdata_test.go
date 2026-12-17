package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	uuidA = "11111111-2222-3333-4444-555555555555"
	uuidB = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uuidC = "01234567-89ab-cdef-0123-456789abcdef"
)

// lsKey 造一个 localStorage 在 leveldb 里的原始键："_" + origin + "\x00\x01" + 键名。
func lsKey(name string) []byte {
	return append([]byte("_http://wails.localhost\x00\x01"), []byte(name)...)
}

// lsValue 造一个 localStorage 的原始值：1 字节编码 + 内容（这里用 Latin1）。
func lsValue(text string) []byte {
	return append([]byte{1}, []byte(text)...)
}

// writeLog 造一个 leveldb 日志文件：一个写批，里面按顺序放 put / delete。
// entry: key 为 nil 表示删除。
func writeLog(t *testing.T, path string, seq uint32, entries ...ldbEntry) {
	t.Helper()
	var body bytes.Buffer
	body.Write([]byte{0, 0, 0, 0, 0, 0, 0, 0})
	body.Write([]byte{byte(len(entries)), 0, 0, 0})
	for _, e := range entries {
		key := lsKey(string(e.key))
		if e.value == nil {
			body.WriteByte(0)
		} else {
			body.WriteByte(1)
		}
		writeVarint(&body, uint64(len(key)))
		body.Write(key)
		if e.value != nil {
			v := lsValue(string(e.value))
			writeVarint(&body, uint64(len(v)))
			body.Write(v)
		}
	}
	rec := body.Bytes()
	binary.LittleEndian.PutUint64(rec[:8], uint64(seq))
	out := make([]byte, 7)
	binary.LittleEndian.PutUint16(out[4:6], uint16(len(rec)))
	out[6] = 1
	out = append(out, rec...)
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeVarint(b *bytes.Buffer, v uint64) {
	for v >= 0x80 {
		b.WriteByte(byte(v) | 0x80)
		v >>= 7
	}
	b.WriteByte(byte(v))
}

// mkWebViewDir 造一个 WebView2 数据目录，返回它的 localStorage leveldb 目录。
func mkWebViewDir(t *testing.T, appData, name string) string {
	t.Helper()
	lv := filepath.Join(appData, name, "EBWebView", "Default", "Local Storage", "leveldb")
	if err := os.MkdirAll(lv, 0o755); err != nil {
		t.Fatal(err)
	}
	return lv
}

// 写日志再读回来：值、删除、多个键。
func TestReadLevelDBLog(t *testing.T) {
	lv := mkWebViewDir(t, t.TempDir(), "some-app.exe")
	writeLog(t, filepath.Join(lv, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.openTabs"), value: []byte(`["a"]`)},
		ldbEntry{key: []byte("emterm.history"), value: []byte(`["ll"]`)},
		ldbEntry{key: []byte("emterm.gone"), value: []byte("x")},
	)
	writeLog(t, filepath.Join(lv, "000004.log"), 5,
		ldbEntry{key: []byte("emterm.gone"), value: nil},
		ldbEntry{key: []byte("emterm.openTabs"), value: []byte(`["a","b"]`)},
	)
	snap, ok := readLevelDB(lv)
	if !ok {
		t.Fatal("应当读出数据")
	}
	if got := string(snap.values["emterm.openTabs"].raw); got != string(lsValue(`["a","b"]`)) {
		t.Fatalf("openTabs 应为后写的那份，got %q", got)
	}
	if _, exists := snap.values["emterm.gone"]; !exists {
		t.Fatal("被删除的键应保留删除标记")
	}
	if snap.values["emterm.gone"].raw != nil {
		t.Fatal("被删除的键值应为空")
	}
	if snap.values["emterm.history"].raw == nil {
		t.Fatal("未改动的键应保留")
	}
	if snap.maxSeq != 6 {
		t.Fatalf("maxSeq = %d, want 6", snap.maxSeq)
	}
}

// snappy：字面量 + 重叠拷贝（"abcd" 后面跟 20 个 "abcd" 的循环）。
func TestSnappyDecode(t *testing.T) {
	// varint(24) + 字面量 "abcd"(tag 0x08) + copy offset 4 len 20 (tag: type2, len-1=19 => (19<<2)|2 = 0x4e, off 04 00)
	// 字面量 4 字节：tag = (4-1)<<2 | 0 = 0x0c；copy：tag 低 2 位 = 2，长度 = (tag>>2)+1 = 20 => (19<<2)|2，
	// offset = 4（小端 2 字节）。输出 "abcd" + "abcd"×5 = 24 字节，与开头的 varint 一致。
	src := []byte{24, 0x0c, 'a', 'b', 'c', 'd', 0x4e, 0x04, 0x00}
	want := "abcd" + strings.Repeat("abcd", 5)
	got, ok := snappyDecode(src)
	if !ok || string(got) != want {
		t.Fatalf("snappyDecode = %q,%v want %q", got, ok, want)
	}
	if _, ok := snappyDecode([]byte{10, 0x08, 'a', 'b', 'c', 'd'}); ok {
		t.Fatal("长度不符应失败")
	}
	// 1 字节 offset：tag 低 2 位 = 1，长度 = 4 + ((tag>>2)&7) = 6，offset = (tag>>5)<<8 | 下一字节 = 3
	// tag = (0<<5) | (2<<2) | 1 = 0x09；"abc" + 从倒数第 3 字节起拷 6 字节 = "abcabcabc"
	if got, ok := snappyDecode([]byte{9, 0x08, 'a', 'b', 'c', 0x09, 0x03}); !ok || string(got) != "abcabcabc" {
		t.Fatalf("1 字节 offset 拷贝不对: %q %v", got, ok)
	}
}

// .ldb 压实表：footer → index 块 → 数据块（不压缩）。
func TestReadLevelDBTable(t *testing.T) {
	lv := mkWebViewDir(t, t.TempDir(), "x.exe")
	// 数据块：两个条目
	var data bytes.Buffer
	// 条目：[共享长度][非共享长度][值长度][非共享键][值]（restart 间隔很大，所以全部不共享）
	putEntry := func(b *bytes.Buffer, key, val []byte) {
		writeVarint(b, 0)
		writeVarint(b, uint64(len(key)))
		writeVarint(b, uint64(len(val)))
		b.Write(key)
		b.Write(val)
	}
	// 表里的键末尾带 8 字节 tag：序列号<<8 | 类型
	k1 := binary.LittleEndian.AppendUint64(lsKey("emterm.a"), 2<<8|1)
	v1 := lsValue("1")
	k2 := binary.LittleEndian.AppendUint64(lsKey("emterm.b"), 3<<8|1)
	v2 := lsValue("2")
	putEntry(&data, k1, v1)
	putEntry(&data, k2, v2)
	data.Write([]byte{0, 0, 0, 0, 1, 0, 0, 0}) // restart[0]=0, count=1
	dataBytes := data.Bytes()
	blk := append(append([]byte(nil), dataBytes...), 0) // 压缩类型 0
	blk = append(blk, 0, 0, 0, 0)                       // crc

	// index 块：一项，key = 最后一个键，value = [offset varint][size varint]
	var idx bytes.Buffer
	ival := []byte{}
	ival = appendVarint(ival, 0)
	ival = appendVarint(ival, uint64(len(dataBytes)))
	putEntry(&idx, k2, ival)
	idx.Write([]byte{0, 0, 0, 0, 1, 0, 0, 0})
	idxBytes := idx.Bytes()
	iblk := append(append([]byte(nil), idxBytes...), 0, 0, 0, 0, 0)

	file := append([]byte(nil), blk...)
	ioff := uint64(len(file))
	file = append(file, iblk...)
	var footer []byte
	footer = appendVarint(footer, 0) // metaindex offset
	footer = appendVarint(footer, 0) // metaindex size
	footer = appendVarint(footer, ioff)
	footer = appendVarint(footer, uint64(len(idxBytes)))
	for len(footer) < ldbFooterSize-8 {
		footer = append(footer, 0)
	}
	file = append(file, footer...)
	file = append(file, ldbMagic...)
	if err := os.WriteFile(filepath.Join(lv, "000003.ldb"), file, 0o644); err != nil {
		t.Fatal(err)
	}

	snap, ok := readLevelDB(lv)
	if !ok {
		t.Fatal("应当读出数据")
	}
	if string(snap.values["emterm.a"].raw) != string(v1) || string(snap.values["emterm.b"].raw) != string(v2) {
		t.Fatalf("读出的值不对: a=%q b=%q", snap.values["emterm.a"].raw, snap.values["emterm.b"].raw)
	}
}

func appendVarint(b []byte, v uint64) []byte {
	var tmp bytes.Buffer
	writeVarint(&tmp, v)
	return append(b, tmp.Bytes()...)
}

// 键名协议：前缀 + 设备 + 会话 ID，设备里带点 / @ / 冒号也能正确拆开。
func TestAIHistoryKeyRoundTrip(t *testing.T) {
	device := "root@192.168.20.110:22"
	key := aiHistoryKey(device, uuidA)
	if key != "emterm.ai.v2.root@192.168.20.110:22."+uuidA {
		t.Fatalf("键名不对: %s", key)
	}
	d, id, ok := splitAIHistoryKey(key)
	if !ok || d != device || id != uuidA {
		t.Fatalf("拆键不对: %q %q %v", d, id, ok)
	}
	for _, bad := range []string{"emterm.ai.v2.x", "emterm.ai.v2." + uuidA, "emterm.ai.history." + uuidA, "emterm.ai.v2.dev." + uuidA + "x"} {
		if _, _, ok := splitAIHistoryKey(bad); ok {
			t.Fatalf("%q 不该是合法的 v2 键", bad)
		}
	}
}

// 合并：不看目录名，只要里面有我们的键就算；AI 历史全部保留，普通设置后写的覆盖先写的。
func TestCollectLocalDataMergesAllDirs(t *testing.T) {
	appData := t.TempDir()
	a := mkWebViewDir(t, appData, "whatever-name.exe")
	writeLog(t, filepath.Join(a, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.tools.w"), value: []byte("300")},
		ldbEntry{key: []byte("emterm.ai.history." + uuidA), value: []byte(`[{"id":"x"}]`)},
	)
	b := mkWebViewDir(t, appData, "renamed-binary")
	writeLog(t, filepath.Join(b, "000005.log"), 1,
		ldbEntry{key: []byte("emterm.tools.w"), value: []byte("418")},
		ldbEntry{key: []byte("emterm.ai.history." + uuidB), value: []byte(`[{"id":"y"}]`)},
	)
	// 别的软件的目录（没有我们的键）：忽略
	c := mkWebViewDir(t, appData, "other-app.exe")
	writeLog(t, filepath.Join(c, "000003.log"), 1, ldbEntry{key: []byte("other.key"), value: []byte("1")})

	// b 是最后在用的目录：用得多，序列号高
	setSeq(t, filepath.Join(b, "000005.log"), 200)

	devA := "root@10.0.0.1:22"
	got := collectLocalData(findLocalSources(appData), func(id string) (string, bool) {
		if id == uuidA {
			return devA, true
		}
		return "", false
	})
	if got.Sources != 2 {
		t.Fatalf("Sources = %d, want 2", got.Sources)
	}
	if got.Values["emterm.tools.w"] != "418" {
		t.Fatalf("界面设置应取最后写入的目录，got %q", got.Values["emterm.tools.w"])
	}
	// 旧键逐条带设备放进 Legacy（前端再拆成每段对话一个 v2 键）
	if len(got.Legacy) != 2 {
		t.Fatalf("Legacy 应有 2 条，got %d", len(got.Legacy))
	}
	devices := map[string]string{}
	for _, l := range got.Legacy {
		devices[l.JSON] = l.Device
	}
	// 查得到设备的用真实设备，查不到的放进「未知设备」
	if devices[`[{"id":"x"}]`] != devA || devices[`[{"id":"y"}]`] != unknownDevice {
		t.Fatalf("设备标注不对: %v", devices)
	}
	if got.Rewritten != 2 {
		t.Fatalf("Rewritten = %d, want 2", got.Rewritten)
	}
	if _, exists := got.Values["emterm.ai.history."+uuidA]; exists {
		t.Fatal("旧键不应原样输出")
	}
	if _, exists := got.Values["other.key"]; exists {
		t.Fatal("别的软件的键不应带进来")
	}
}

// 同一个 AI 会话在两个目录里都有：取内容更长（更新）的那份。
func TestCollectLocalDataAIHistoryPrefersLonger(t *testing.T) {
	appData := t.TempDir()
	a := mkWebViewDir(t, appData, "a.exe")
	writeLog(t, filepath.Join(a, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.ai.v2.dev." + uuidA), value: []byte(`[{"id":"x"}]`)},
	)
	b := mkWebViewDir(t, appData, "b.exe")
	writeLog(t, filepath.Join(b, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.ai.v2.dev." + uuidA), value: []byte(`[{"id":"x"},{"id":"y"}]`)},
	)
	// a 是最后在用的目录（序列号更高），但这段对话内容更短：对话只增不减，应取更长的那份
	setSeq(t, filepath.Join(a, "000003.log"), 300)
	got := collectLocalData(findLocalSources(appData), func(string) (string, bool) { return "", false })
	if got.Values["emterm.ai.v2.dev."+uuidA] != `[{"id":"x"},{"id":"y"}]` {
		t.Fatalf("应取更长的历史，got %q", got.Values["emterm.ai.v2.dev."+uuidA])
	}
}

// 用户反馈过的真实问题：12 月初只开过一次的旧目录里存着当时的界面状态（侧栏 242、工具面板一排卡片），
// 用户后来早就收掉了；如果把这些旧设置合并进来，界面会被撑乱。界面设置只认最后在用的那个目录。
func TestCollectLocalDataSettingsOnlyFromLastUsedDir(t *testing.T) {
	appData := t.TempDir()
	// 很早的目录：一堆过时的界面设置
	old := mkWebViewDir(t, appData, "emterm-v0.2.5-windows-amd64.exe")
	writeLog(t, filepath.Join(old, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.sidebar.w"), value: []byte("242")},
		ldbEntry{key: []byte("emterm.tools.layout"), value: []byte(`[{"id":"all","group":"top"}]`)},
		ldbEntry{key: []byte("emterm.tools.w"), value: []byte("418")},
		ldbEntry{key: []byte("emterm.openTabs"), value: []byte(`["a","b","c","d"]`)},
		ldbEntry{key: []byte("emterm.ai.permission"), value: []byte("plan")},
		ldbEntry{key: []byte("emterm.ai.history." + uuidC), value: []byte(`[{"id":"z","messages":[{}]}]`)},
	)
	setSeq(t, filepath.Join(old, "000003.log"), 5)
	// 最后在用的目录：只有自己现在的设置
	cur := mkWebViewDir(t, appData, "whatever.exe")
	writeLog(t, filepath.Join(cur, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.tools.w"), value: []byte("541")},
		ldbEntry{key: []byte("emterm.openTabs"), value: []byte(`["a"]`)},
		ldbEntry{key: []byte("emterm.ai.permission"), value: []byte("full")},
	)
	setSeq(t, filepath.Join(cur, "000003.log"), 290)

	got := collectLocalData(findLocalSources(appData), func(string) (string, bool) { return "", false })
	// 当前目录的设置原样保留
	if got.Values["emterm.tools.w"] != "541" || got.Values["emterm.openTabs"] != `["a"]` {
		t.Fatalf("界面设置应以最后在用的目录为准: %v", got.Values)
	}
	// AI 权限每次打开都用默认档：不管哪个目录里存了什么档位，都不带进来
	if _, exists := got.Values["emterm.ai.permission"]; exists {
		t.Fatalf("AI 权限档位不该被迁移: %q", got.Values["emterm.ai.permission"])
	}
	// 旧目录里独有的设置绝不能翻出来
	for _, k := range []string{"emterm.sidebar.w", "emterm.tools.layout"} {
		if _, exists := got.Values[k]; exists {
			t.Fatalf("旧目录里的界面设置 %s 不该被合并进来", k)
		}
	}
	// 但旧目录里的 AI 历史照样要保留
	if len(got.Legacy) != 1 {
		t.Fatalf("旧目录的 AI 历史应保留，got %d", len(got.Legacy))
	}
}

// 最后在用的目录里被删掉的键，不能从旧目录里复活。
func TestCollectLocalDataDeletedSettingStaysDeleted(t *testing.T) {
	appData := t.TempDir()
	old := mkWebViewDir(t, appData, "old.exe")
	writeLog(t, filepath.Join(old, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.tools.layout"), value: []byte(`[{"id":"all"}]`)},
	)
	cur := mkWebViewDir(t, appData, "cur.exe")
	writeLog(t, filepath.Join(cur, "000003.log"), 100,
		ldbEntry{key: []byte("emterm.tools.w"), value: []byte("300")},
		ldbEntry{key: []byte("emterm.tools.layout"), value: []byte(`[{"id":"all"}]`)},
	)
	writeLog(t, filepath.Join(cur, "000004.log"), 150,
		ldbEntry{key: []byte("emterm.tools.layout"), value: nil},
	)

	got := collectLocalData(findLocalSources(appData), func(string) (string, bool) { return "", false })
	if _, exists := got.Values["emterm.tools.layout"]; exists {
		t.Fatal("最后在用的目录里已删除的设置不该从旧目录复活")
	}
}

// 命令历史：同键在多个目录里都有时取条数更多的那份（只增不减）。
func TestCollectLocalDataCommandHistoryTakesLonger(t *testing.T) {
	appData := t.TempDir()
	a := mkWebViewDir(t, appData, "a.exe")
	writeLog(t, filepath.Join(a, "000003.log"), 1,
		ldbEntry{key: []byte("emterm.history.root@10.0.0.1:22"), value: []byte(`["ll","df -h","top"]`)},
	)
	b := mkWebViewDir(t, appData, "b.exe")
	writeLog(t, filepath.Join(b, "000003.log"), 50,
		ldbEntry{key: []byte("emterm.history.root@10.0.0.1:22"), value: []byte(`["ll"]`)},
	)
	got := collectLocalData(findLocalSources(appData), func(string) (string, bool) { return "", false })
	if got.Values["emterm.history.root@10.0.0.1:22"] != `["ll","df -h","top"]` {
		t.Fatalf("命令历史应取条数更多的那份，got %q", got.Values["emterm.history.root@10.0.0.1:22"])
	}
}

// setSeq 把一个测试日志文件里写批的序列号改成 seq（模拟「这个目录被用了很多次」）。
func setSeq(t *testing.T, path string, seq uint32) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint64(data[7:15], uint64(seq))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
