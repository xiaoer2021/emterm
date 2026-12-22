package store

import (
	"encoding/json"
	"os"
	"testing"
)

func TestProtectRoundTrip(t *testing.T) {
	cases := [][]byte{
		[]byte("p@ssw0rd"),
		[]byte("中文密码 with spaces"),
		[]byte(""),
	}
	for _, in := range cases {
		sealed, err := protect(in)
		if err != nil {
			t.Fatalf("protect(%q): %v", in, err)
		}
		out, err := unprotect(sealed)
		if err != nil {
			t.Fatalf("unprotect(%q): %v", in, err)
		}
		if string(out) != string(in) {
			t.Fatalf("round trip mismatch: got %q want %q", out, in)
		}
	}
}

func TestStoreCRUD(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AppData", dir)

	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}

	v, err := s.Save(SessionInput{
		Name:     "test",
		Host:     "example.com",
		Port:     2222,
		User:     "alice",
		Auth:     AuthPassword,
		Password: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !v.HasPassword {
		t.Fatal("expected HasPassword")
	}

	pw, err := s.Password(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pw != "secret" {
		t.Fatalf("password = %q", pw)
	}

	// saving again without password keeps the stored one
	if _, err := s.Save(SessionInput{ID: v.ID, Name: "test2", Host: "example.com", Port: 2222, User: "alice", Auth: AuthPassword}); err != nil {
		t.Fatal(err)
	}
	if pw, _ := s.Password(v.ID); pw != "secret" {
		t.Fatalf("password lost on update: %q", pw)
	}

	if len(s.Sessions()) != 1 {
		t.Fatalf("sessions = %d", len(s.Sessions()))
	}
	if err := s.Delete(v.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.Sessions()) != 0 {
		t.Fatal("delete failed")
	}

	// reopen from disk
	raw, err := os.ReadFile(s.Path())
	if err != nil || len(raw) == 0 {
		t.Fatalf("config not persisted: %v", err)
	}
	if json.Valid(raw) {
		t.Fatal("配置文件应该是加密的，不能是明文 JSON")
	}
	plain, err := unprotect(raw)
	if err != nil {
		t.Fatalf("unprotect: %v", err)
	}
	if !json.Valid(plain) {
		t.Fatal("decrypted config is not valid json")
	}
}

func TestClearVncPass(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AppData", dir)

	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}

	v, err := s.Save(SessionInput{
		Name:    "desk",
		Host:    "example.com",
		Port:    22,
		User:    "alice",
		Auth:    AuthPassword,
		VncPass: "vnc-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !v.HasVncPass {
		t.Fatal("expected HasVncPass")
	}

	// 留空 = 不改动
	if _, err := s.Save(SessionInput{ID: v.ID, Name: "desk", Host: "example.com", Port: 22, User: "alice", Auth: AuthPassword}); err != nil {
		t.Fatal(err)
	}
	if pw, _ := s.VncPassword(v.ID); pw != "vnc-secret" {
		t.Fatalf("留空不该清掉密码，实际 = %q", pw)
	}

	// 显式要求清除才能删掉
	got, err := s.Save(SessionInput{
		ID:           v.ID,
		Name:         "desk",
		Host:         "example.com",
		Port:         22,
		User:         "alice",
		Auth:         AuthPassword,
		ClearVncPass: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.HasVncPass {
		t.Fatal("ClearVncPass 之后不该还有密码")
	}
	if pw, _ := s.VncPassword(v.ID); pw != "" {
		t.Fatalf("密码没删干净：%q", pw)
	}
}

func TestAIFileModeSettings(t *testing.T) {
	if got := DefaultSettings().AIFileMode; got != "auto" {
		t.Fatalf("默认 AIFileMode = %q, want auto", got)
	}
	for _, mode := range []string{"auto", "local", "remote"} {
		if got := mergeSettings(DefaultSettings(), Settings{AIFileMode: mode}).AIFileMode; got != mode {
			t.Errorf("合法值 %q 被改成了 %q", mode, got)
		}
	}
	for _, bad := range []string{"", "server", "LOCAL", "本机"} {
		if got := mergeSettings(DefaultSettings(), Settings{AIFileMode: bad}).AIFileMode; got != "auto" {
			t.Errorf("非法值 %q 应回退 auto，实际 %q", bad, got)
		}
	}

	dir := t.TempDir()
	t.Setenv("AppData", dir)
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	set := s.Settings()
	set.AIFileMode = "local"
	if err := s.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Settings().AIFileMode; got != "local" {
		t.Fatalf("AIFileMode 没有持久化: %q", got)
	}
}
