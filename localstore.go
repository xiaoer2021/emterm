package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// 本文件只读地解析 WebView2（Chromium）的 localStorage 持久化文件，把本程序历次版本
// 散落在各个数据目录里的数据找回来、合并成一份，再交给前端写进当前的 WebView2 数据目录。
//
// 为什么不再整目录复制（v0.4.16 的做法）：Wails 默认把数据放在 %APPDATA%\<exe 文件名>，
// 用户每换一个版本的 exe 就多一份目录，AI 历史因此被切成好几份、窗口里只看得到其中一份。
// 要解决的是「数据跟着程序走，而不是跟着 exe 文件名走」：只要 localStorage 的键是我们
// 自己的前缀，不管它存在哪个目录下，都算我们的数据。
//
// leveldb 格式要点（与 Chromium 的 DOMStorage 用法一致）：
//   - 日志文件（.log）：32KB 一个块，每条记录 7 字节头 (crc32, len, type)，type 1 完整 /
//     2 首片 / 3 中片 / 4 末片；记录体是写批：8 字节序列号 + 4 字节条数 + 若干条
//     [类型 1 字节][键长 varint][键][值长 varint][值]，类型 0 = 删除。
//   - 压实表（.ldb）：文件尾 48 字节 footer 给出 metaindex / index 块的位置，index 块里
//     每项的值是 [块偏移 varint][块长度 varint]，块尾 1 字节压缩类型 + 4 字节 crc，
//     数据块内条目按前缀压缩，块类型 0 = 不压缩，1 = snappy。
//   - localStorage 的键形如 "_http://wails.localhost\x00\x01emterm.xxx"，值的第 1 个字节
//     是编码（0 = UTF-16LE，1 = Latin1），后面是内容。

// 我们自己的键前缀：所有本地数据（AI 历史、命令历史、布局等）都用它开头，与 exe 文件名无关。
const emtermKeyPrefix = "emterm."

// 旧版 AI 会话历史的键前缀（v0.4.16 及以前）：按「保存的会话 ID」分键，迁移时改写成 v2 键。
const legacyAIHistoryPrefix = "emterm.ai.history."

// v2 AI 会话历史的键前缀，完整键名 = emterm.ai.v2.<设备>.<会话ID>。
const aiHistoryV2Prefix = "emterm.ai.v2."

// leveldb 表（.ldb）文件尾固定长度。
const ldbFooterSize = 48

// leveldb 表的 magic number。
var ldbMagic = []byte{0x57, 0xfb, 0x80, 0x8b, 0x24, 0x75, 0x47, 0xdb}

var errLdbCorrupt = errors.New("leveldb 文件损坏")

// ldbEntry 是 leveldb 里的一条记录：用户键、原始值与内部 tag。
type ldbEntry struct {
	key   []byte
	value []byte
	// 低 8 位是类型（0 = 删除，1 = 写入），高位是序列号。
	tag uint64
}

// ldbValue 是一个条目解析后的样子。
type ldbValue struct {
	// 序列号，多个目录之间比较新旧用。
	seq uint64
	// 原始值（localStorage 编码）；nil 表示已删除。
	raw []byte
}

// ldbSnapshot 是一个 leveldb 目录的最终状态：键 → 最新一条记录。
type ldbSnapshot struct {
	values map[string]ldbValue
	// 目录里见过的最大序列号。
	maxSeq uint64
}

// getVarint 解析 leveldb 的 varint（小端 base-128）。
func getVarint(b []byte, i int) (uint64, int, bool) {
	var v uint64
	shift := uint(0)
	for k := 0; k < 10; k++ {
		if i >= len(b) {
			return 0, i, false
		}
		c := b[i]
		i++
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, i, true
		}
		shift += 7
	}
	return 0, i, false
}

// snappyDecode 解开一个 snappy 块（块格式）。解不出来返回 false。
func snappyDecode(src []byte) ([]byte, bool) {
	// 开头 varint 是解压后的长度
	ulen, i, ok := getVarint(src, 0)
	if !ok || ulen > 64<<20 {
		return nil, false
	}
	dst := make([]byte, 0, ulen)
	for i < len(src) {
		tag := src[i]
		i++
		switch tag & 3 {
		case 0: // 字面量
			n := int(tag >> 2)
			if n >= 60 {
				nb := n - 59
				if i+nb > len(src) {
					return nil, false
				}
				n = 0
				for k := nb - 1; k >= 0; k-- {
					n = n<<8 | int(src[i+k])
				}
				i += nb
			}
			n++
			if i+n > len(src) {
				return nil, false
			}
			dst = append(dst, src[i:i+n]...)
			i += n
		case 1: // 1 字节 offset 的拷贝
			if i >= len(src) {
				return nil, false
			}
			n := 4 + (int(tag)>>2)&7
			off := int(tag>>5)<<8 | int(src[i])
			i++
			if off <= 0 || off > len(dst) {
				return nil, false
			}
			for k := 0; k < n; k++ {
				dst = append(dst, dst[len(dst)-off])
			}
		case 2: // 2 字节 offset
			if i+2 > len(src) {
				return nil, false
			}
			n := int(tag>>2) + 1
			off := int(binary.LittleEndian.Uint16(src[i:]))
			i += 2
			if off <= 0 || off > len(dst) {
				return nil, false
			}
			for k := 0; k < n; k++ {
				dst = append(dst, dst[len(dst)-off])
			}
		default: // 4 字节 offset
			if i+4 > len(src) {
				return nil, false
			}
			n := int(tag>>2) + 1
			off := int(binary.LittleEndian.Uint32(src[i:]))
			i += 4
			if off <= 0 || off > len(dst) {
				return nil, false
			}
			for k := 0; k < n; k++ {
				dst = append(dst, dst[len(dst)-off])
			}
		}
	}
	if uint64(len(dst)) != ulen {
		return nil, false
	}
	return dst, true
}

// ldbBlock 取出一个块并解压。布局：[块内容 size 字节][1 字节压缩类型][4 字节 crc32c]。
func ldbBlock(file []byte, off, size uint64) ([]byte, error) {
	if off > uint64(len(file)) || size+5 > uint64(len(file))-off {
		return nil, errLdbCorrupt
	}
	raw := file[off : off+size]
	switch file[off+size] {
	case 0:
		return raw, nil
	case 1:
		out, ok := snappyDecode(raw)
		if !ok {
			return nil, fmt.Errorf("%w: snappy 解压失败", errLdbCorrupt)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: 未知的块压缩类型 %d", errLdbCorrupt, file[off+size])
	}
}

// ldbBlockEntries 遍历块里的条目。块格式：条目… + restart 数组 + restart 个数。
// 每个条目：[共享长度 varint][非共享长度 varint][值长度 varint][非共享键][值]。
func ldbBlockEntries(block []byte, fn func(key, value []byte) error) error {
	if len(block) < 4 {
		return errLdbCorrupt
	}
	nrest := int(binary.LittleEndian.Uint32(block[len(block)-4:]))
	end := len(block) - 4 - nrest*4
	if nrest < 0 || end < 0 {
		return errLdbCorrupt
	}
	var key []byte
	for i := 0; i < end; {
		shared, ni, ok := getVarint(block, i)
		if !ok {
			return errLdbCorrupt
		}
		nonShared, nj, ok := getVarint(block, ni)
		if !ok {
			return errLdbCorrupt
		}
		vlen, nk, ok := getVarint(block, nj)
		if !ok {
			return errLdbCorrupt
		}
		i = nk
		if int(shared) > len(key) || i+int(nonShared)+int(vlen) > end {
			return errLdbCorrupt
		}
		key = append(key[:shared], block[i:i+int(nonShared)]...)
		i += int(nonShared)
		val := block[i : i+int(vlen)]
		i += int(vlen)
		if err := fn(key, val); err != nil {
			return err
		}
	}
	return nil
}

// ldbRead 读取一个 .ldb 压实表里的全部条目。
// 同一个用户键可能有多个版本（不同序列号），调用方取序列号最大的那个。
func ldbRead(file []byte, fn func(e ldbEntry) error) error {
	if len(file) < ldbFooterSize || !bytes.Equal(file[len(file)-8:], ldbMagic) {
		return errLdbCorrupt
	}
	footer := file[len(file)-ldbFooterSize : len(file)-8]
	// footer: metaindex 偏移、metaindex 长度、index 偏移、index 长度、填充、magic
	_, i, ok := getVarint(footer, 0)
	if !ok {
		return errLdbCorrupt
	}
	_, i, ok = getVarint(footer, i)
	if !ok {
		return errLdbCorrupt
	}
	ioff, i, ok := getVarint(footer, i)
	if !ok {
		return errLdbCorrupt
	}
	isize, _, ok := getVarint(footer, i)
	if !ok {
		return errLdbCorrupt
	}
	index, err := ldbBlock(file, ioff, isize)
	if err != nil {
		return err
	}
	return ldbBlockEntries(index, func(_, v []byte) error {
		off, j, ok := getVarint(v, 0)
		if !ok {
			return errLdbCorrupt
		}
		size, _, ok := getVarint(v, j)
		if !ok {
			return errLdbCorrupt
		}
		blk, err := ldbBlock(file, off, size)
		if err != nil {
			return err
		}
		return ldbBlockEntries(blk, func(k, val []byte) error {
			if len(k) < 8 {
				return errLdbCorrupt
			}
			tag := binary.LittleEndian.Uint64(k[len(k)-8:])
			return fn(ldbEntry{key: k[:len(k)-8], value: val, tag: tag})
		})
	})
}

// logRead 读取一个 .log 日志文件里的全部条目，按写入顺序交给 fn。
// 每条记录 = 7 字节头 + 记录体；记录体是写批：8 字节序列号 + 4 字节条数 + 若干条目。
func logRead(file []byte, fn func(e ldbEntry) error) error {
	var rec []byte
	for pos := 0; pos+7 <= len(file); {
		n := int(binary.LittleEndian.Uint16(file[pos+4 : pos+6]))
		typ := file[pos+6]
		if n == 0 && typ == 0 {
			break
		}
		if pos+7+n > len(file) {
			break
		}
		frag := file[pos+7 : pos+7+n]
		switch typ {
		case 1, 2:
			rec = append(rec[:0], frag...)
		case 3, 4:
			rec = append(rec, frag...)
		default:
			// 未知类型（0 = 填充）：当坏记录处理，后面的内容不可信
			return nil
		}
		pos += 7 + n
		if typ == 1 || typ == 4 {
			if err := logBatch(rec, fn); err != nil {
				return err
			}
			rec = rec[:0]
		}
	}
	return nil
}

// logBatch 解析一个写批记录体。
func logBatch(rec []byte, fn func(e ldbEntry) error) error {
	if len(rec) < 12 {
		return errLdbCorrupt
	}
	seq := binary.LittleEndian.Uint64(rec[:8])
	i := 12
	for i < len(rec) {
		typ := rec[i]
		i++
		klen, ni, ok := getVarint(rec, i)
		if !ok || ni+int(klen) > len(rec) {
			return errLdbCorrupt
		}
		key := rec[ni : ni+int(klen)]
		i = ni + int(klen)
		switch typ {
		case 1:
			vlen, nj, ok := getVarint(rec, i)
			if !ok || nj+int(vlen) > len(rec) {
				return errLdbCorrupt
			}
			val := rec[nj : nj+int(vlen)]
			if err := fn(ldbEntry{key: key, value: val, tag: seq<<8 | 1}); err != nil {
				return err
			}
			i = nj + int(vlen)
		case 0:
			if err := fn(ldbEntry{key: key, tag: seq << 8}); err != nil {
				return err
			}
		default:
			return errLdbCorrupt
		}
		seq++
	}
	return nil
}

// lsDecodeValue 把 localStorage 的原始值解码成文本：第 1 个字节是编码，后面是内容。
func lsDecodeValue(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	switch raw[0] {
	case 0: // UTF-16LE，带 BOM 也照样解
		if len(raw)&1 != 1 {
			return "", false
		}
		u := make([]uint16, len(raw)/2)
		for k := range u {
			u[k] = binary.LittleEndian.Uint16(raw[1+2*k:])
		}
		return string(utf16.Decode(u)), true
	case 1: // Latin1
		b := make([]byte, 0, len(raw)-1)
		for _, c := range raw[1:] {
			b = append(b, c)
		}
		return string(b), true
	}
	return "", false
}

// readLevelDB 读取一个 localStorage 的 leveldb 目录，得到键 → 最新值。
//
// Chromium 的 localStorage 库把所有 origin 放在同一个库里，键 = "_" + origin + "\x00\x01" + 键名；
// 另有 "META:<origin>"、"VERSION" 这类内部键。我们只认 origin 后面的键名以 emterm. 开头的。
// 读不到 / 损坏的文件跳过（Chromium 自己也是这样恢复的），只要读到至少一个文件就算成功。
func readLevelDB(dir string) (ldbSnapshot, bool) {
	snap := ldbSnapshot{values: map[string]ldbValue{}}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return snap, false
	}
	// 文件名里的编号越小越旧（000003.ldb 早于 000005.log）；同一编号下先读表再读日志
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		n := strings.ToLower(e.Name())
		if strings.HasSuffix(n, ".ldb") || strings.HasSuffix(n, ".sst") || strings.HasSuffix(n, ".log") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	// .ldb 排在 .log 前面（同一编号时表先于日志写入）
	apply := func(e ldbEntry) error {
		name, ok := lsKeyName(e.key)
		if !ok {
			return nil
		}
		seq, typ := e.tag>>8, e.tag&0xff
		if seq > snap.maxSeq {
			snap.maxSeq = seq
		}
		if old, exists := snap.values[name]; exists && old.seq > seq {
			return nil
		}
		if typ == 0 {
			snap.values[name] = ldbValue{seq: seq, raw: nil}
		} else {
			snap.values[name] = ldbValue{seq: seq, raw: append([]byte(nil), e.value...)}
		}
		return nil
	}
	used := 0
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		lower := strings.ToLower(n)
		if strings.HasSuffix(lower, ".log") {
			if logRead(data, apply) == nil {
				used++
			}
		} else if ldbRead(data, apply) == nil {
			used++
		}
	}
	return snap, used > 0
}

// lsKeyName 从 leveldb 的原始键里取出 localStorage 的键名；不是用户数据（META:、VERSION）返回 false。
// 原始键 = "_" + origin + "\x00\x01" + 键名。
func lsKeyName(raw []byte) (string, bool) {
	if len(raw) == 0 || raw[0] != '_' {
		return "", false
	}
	i := bytes.Index(raw, []byte{'\x00', '\x01'})
	if i < 0 {
		return "", false
	}
	name := raw[i+2:]
	// 键名是 Latin1 存的（Chromium 对 ASCII 键名用这种编码）
	return string(name), len(name) > 0
}

// aiDevice 返回一台设备的标识：user@host:port，与命令历史的作用域一致。
func aiDevice(user, host string, port int) string {
	return fmt.Sprintf("%s@%s:%d", user, host, port)
}

// aiHistoryKey 生成 v2 AI 会话历史的键名：前缀 + 设备 + 会话 ID。
func aiHistoryKey(device, chatID string) string {
	return aiHistoryV2Prefix + device + "." + chatID
}

// splitAIHistoryKey 拆开 v2 键，得到设备与会话 ID。会话 ID 是 36 位的 UUID，
// 设备里虽然也有点和冒号，但从末尾定位不会有歧义。
func splitAIHistoryKey(name string) (device, chatID string, ok bool) {
	if !strings.HasPrefix(name, aiHistoryV2Prefix) {
		return "", "", false
	}
	rest := name[len(aiHistoryV2Prefix):]
	if len(rest) < 36+1 || !isUUID(rest[len(rest)-36:]) || rest[len(rest)-37] != '.' {
		return "", "", false
	}
	return rest[:len(rest)-37], rest[len(rest)-36:], true
}

// LocalData 是合并后交给前端的本地数据。
type LocalData struct {
	// 键 → 文本内容：普通设置（命令历史、布局、宽度…）和已经是 v2 键的 AI 历史。
	Values map[string]string `json:"values"`
	// 旧版 AI 历史原样列出：同一个保存会话在不同目录里是各自独立发生的对话，ID 不重复，
	// 必须全部交给前端按对话 ID 去重，不能在这里按「同键取一份」合并（那会丢对话）。
	Legacy []LegacyAIHistory `json:"legacy"`
	// 合并了几个数据目录（0 = 没找到任何本程序的数据）。
	Sources int `json:"sources"`
	// 其中带回了多少个旧版 AI 历史键（只用来给用户提示）。
	Rewritten int `json:"rewritten"`
}

// LegacyAIHistory 是一个旧版的 AI 历史键：设备 + 原始 JSON（同一个保存会话下的多段对话）。
type LegacyAIHistory struct {
	Device string `json:"device"`
	// localStorage 里的原始文本：ChatSnapshot 的 JSON 数组
	JSON string `json:"json"`
}

// localSource 是一个含本程序数据的 WebView2 数据目录。
type localSource struct {
	// 目录最后写入时间，用来决定覆盖顺序
	written time.Time
	snap    ldbSnapshot
}

// findLocalSources 扫描 appData 下所有目录，找出 localStorage 里有 emterm. 键的，
// 按最后写入时间从旧到新排序。不按目录名判断，exe 叫什么、数据放在哪都无所谓。
func findLocalSources(appData string) []localSource {
	ents, err := os.ReadDir(appData)
	if err != nil {
		return nil
	}
	var out []localSource
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		lv := filepath.Join(appData, e.Name(), "EBWebView", "Default", "Local Storage", "leveldb")
		snap, ok := readLevelDB(lv)
		if !ok {
			continue
		}
		ours := false
		for name := range snap.values {
			if strings.HasPrefix(name, emtermKeyPrefix) {
				ours = true
				break
			}
		}
		if !ours {
			continue
		}
		written := time.Time{}
		if files, err := os.ReadDir(lv); err == nil {
			for _, f := range files {
				if st, err := f.Info(); err == nil && st.ModTime().After(written) {
					written = st.ModTime()
				}
			}
		}
		out = append(out, localSource{written: written, snap: snap})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].written.Before(out[j].written) })
	return out
}

// collectLocalData 把所有目录里的本程序数据合并成一份。
//
//   - 普通设置（布局、宽度、命令历史…）：同键冲突时后写的目录覆盖先写的。
//   - v2 AI 会话历史：同一段对话在多个目录里都有时取内容更长的（对话只增不减，更长 = 更新）；
//     不同的对话是不同的键，互不冲突。
//   - 旧版键（emterm.ai.history.<保存的会话ID>）不在这里合并，逐条放进 Legacy 交给前端：
//     同一个保存会话在不同目录里是各自独立的对话（对话 ID 不重复），全部保留。设备用
//     deviceOf 查，查不到的放进「未归类设备」，照样显示，不丢。
func collectLocalData(appData string, deviceOf func(savedID string) (string, bool)) LocalData {
	out := LocalData{Values: map[string]string{}}
	srcs := findLocalSources(appData)
	out.Sources = len(srcs)
	for _, s := range srcs {
		for name, v := range s.snap.values {
			if !strings.HasPrefix(name, emtermKeyPrefix) || v.raw == nil {
				continue
			}
			txt, ok := lsDecodeValue(v.raw)
			if !ok {
				continue
			}
			// 旧版 AI 历史键：值是「同一个保存会话下的多段对话」。这里只标注它属于哪台设备，
			// 原样交给前端拆成每段对话一个 v2 键（前端知道对话的数据结构）。
			if savedID := strings.TrimPrefix(name, legacyAIHistoryPrefix); savedID != name && isUUID(savedID) {
				out.Rewritten++
				device := unknownDevice
				if d, ok := deviceOf(savedID); ok {
					device = d
				}
				out.Legacy = append(out.Legacy, LegacyAIHistory{Device: device, JSON: txt})
				continue
			}
			// v2 AI 历史：同一段对话在多个目录里都有时取更长（更新）的那份；其余后写的覆盖先写的
			if old, exists := out.Values[name]; exists && strings.HasPrefix(name, aiHistoryV2Prefix) && len(old) >= len(txt) {
				continue
			}
			out.Values[name] = txt
		}
	}
	return out
}

// unknownDevice 是查不到对应设备时 AI 历史放进来的归档设备名。
const unknownDevice = "未知设备"

// LocalData 是给前端的绑定方法：返回合并好的本地数据。前端在启动时把它写进当前 WebView2
// 数据目录的 localStorage，以后所有数据都在固定目录、统一键名下，不再依赖 exe 文件名。
func (a *App) LocalData() LocalData {
	deviceOf := func(savedID string) (string, bool) {
		if a.store == nil {
			return "", false
		}
		s, err := a.store.Session(savedID)
		if err != nil {
			return "", false
		}
		return aiDevice(s.User, s.Host, s.Port), true
	}
	return collectLocalData(appDataDir(), deviceOf)
}
