package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSanitizeRelPath(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"user/main.zip", "user/main.zip", true},
		{"/user/main.zip", "user/main.zip", true},
		{"user//sub/a.txt", "user/sub/a.txt", true},
		{"user/../a.txt", "", false},
		{"../a.txt", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, err := SanitizeRelPath(c.in)
		if (err == nil) != c.ok {
			t.Fatalf("SanitizeRelPath(%q) err=%v", c.in, err)
		}
		if c.ok && got != c.want {
			t.Fatalf("SanitizeRelPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSafeJoin(t *testing.T) {
	base := t.TempDir()
	if _, err := SafeJoin(base, "../x"); err == nil {
		t.Fatal("expected traversal error")
	}
	if _, err := SafeJoin(base, "a/../../x"); err == nil {
		t.Fatal("expected traversal error")
	}
	got, err := SafeJoin(base, "a/b.txt")
	if err != nil || got != filepath.Join(base, "a", "b.txt") {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := UniquePath(dir, "a.txt")
	if got != filepath.Join(dir, "a (1).txt") {
		t.Fatalf("got %q", got)
	}
	if err := os.WriteFile(got, []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	got = UniquePath(dir, "a.txt")
	if got != filepath.Join(dir, "a (2).txt") {
		t.Fatalf("got %q", got)
	}
}
