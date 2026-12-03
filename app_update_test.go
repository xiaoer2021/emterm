package main

import (
	"os"
	"testing"
)

func TestSemverNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"1.0.1", "1.0.0", true},
		{"1.1.0", "1.0.9", true},
		{"2.0.0", "1.9.9", true},
		{"1.0.0", "1.0.0", false},
		{"0.9.9", "1.0.0", false},
		{"v0.2.0", "v0.1.0", true},
		{"1.0", "1.0.0", false},
		{"1.0.0-beta", "1.0.0", false},
		{"", "0.1.0", false},
	}
	for _, c := range cases {
		if got := semverNewer(c.latest, c.current); got != c.want {
			t.Errorf("semverNewer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestInfoFromTag(t *testing.T) {
	info := infoFromTag("owner/repo", "v9.9.9")
	if info.Latest != "9.9.9" {
		t.Fatalf("latest = %q", info.Latest)
	}
	if info.PageURL != "https://github.com/owner/repo/releases/tag/v9.9.9" {
		t.Errorf("page url = %q", info.PageURL)
	}
	if info.AssetURL != "https://github.com/owner/repo/releases/download/v9.9.9/emterm.exe" {
		t.Errorf("asset url = %q", info.AssetURL)
	}
	if !info.HasUpdate {
		t.Error("9.9.9 应该比当前版本新")
	}
	if infoFromTag("owner/repo", "v0.0.0").HasUpdate {
		t.Error("0.0.0 不该被判为有更新")
	}
}

func TestParseVer(t *testing.T) {
	got := parseVer("v1.2.3")
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("parseVer = %v", got)
	}
}

// 需要联网，默认跳过：EMTERM_LIVE_UPDATE=1 go test -run TestCheckUpdateLive ./...
func TestCheckUpdateLive(t *testing.T) {
	if os.Getenv("EMTERM_LIVE_UPDATE") != "1" {
		t.Skip("设置 EMTERM_LIVE_UPDATE=1 才跑真实检查")
	}
	app := &App{}
	info := app.CheckUpdate()
	if info.Error != "" {
		t.Fatalf("检查失败：%s", info.Error)
	}
	t.Logf("current=%s latest=%s hasUpdate=%v asset=%s", info.Current, info.Latest, info.HasUpdate, info.AssetName)
}

// atom 兜底路径：不消耗 API 配额，但要拿到版本号、说明和 exe 地址
func TestFetchReleaseFallbackLive(t *testing.T) {
	if os.Getenv("EMTERM_LIVE_UPDATE") != "1" {
		t.Skip("设置 EMTERM_LIVE_UPDATE=1 才跑真实请求")
	}
	info, err := fetchReleaseFallback(updateRepo)
	if err != nil {
		t.Fatalf("atom 兜底失败：%v", err)
	}
	if info.Latest == "" {
		t.Fatal("没拿到版本号")
	}
	if info.Notes == "" || info.Notes == "（暂时拿不到这一版的详细说明）" {
		t.Fatalf("没拿到更新说明：%q", info.Notes)
	}
	if info.AssetURL == "" {
		t.Fatal("没拿到 exe 下载地址")
	}
	t.Logf("latest=%s asset=%s\n%s", info.Latest, info.AssetName, info.Notes[:min(120, len(info.Notes))])
}

func TestHTMLToText(t *testing.T) {
	got := htmlToText("<h2>界面</h2>\n<ul>\n<li>第一项</li>\n<li>A &amp; B</li>\n</ul>")
	want := "## 界面\n- 第一项\n- A & B"
	if got != want {
		t.Fatalf("htmlToText =\n%q\nwant\n%q", got, want)
	}
}
