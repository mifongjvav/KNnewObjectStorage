package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"KNnewObjectStorage/internal/archive"
	"KNnewObjectStorage/internal/download"
	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/vault"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestPrivacyName(t *testing.T) {
	a := privacyName("abc", "a.txt")
	b := privacyName("abc", "a.txt")
	c := privacyName("abc", "b.txt")
	d := privacyName("def", "a.txt")
	if a != b {
		t.Fatal("privacyName should be deterministic")
	}
	if a == c || a == d {
		t.Fatal("privacyName should depend on name and content hash")
	}
	if len(a) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(a))
	}
}

func TestForbidden(t *testing.T) {
	for _, name := range []string{"a.html", "b.PY", "c.tar", "d.7z"} {
		if !IsForbiddenExt(name) {
			t.Fatalf("%s should be forbidden", name)
		}
	}
	for _, name := range []string{"a.zip", "b.txt", "c.png", "d.docx"} {
		if IsForbiddenExt(name) {
			t.Fatalf("%s should be allowed", name)
		}
	}
}

func TestImportIndexPlainAndEncrypted(t *testing.T) {
	f := model.IndexFile{
		Format:    model.IndexFormat,
		Schema:    model.IndexSchema,
		AccountID: "42",
		Version:   3,
		Entries:   []model.IndexEntry{{ID: "x", Name: "a", RemotePath: "42/a", UploadedAt: time.Now()}},
	}
	raw, _ := json.Marshal(f)
	got, err := ImportIndex(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 3 || len(got.Entries) != 1 {
		t.Fatalf("got %+v", got)
	}
	enc, err := vault.Encrypt("pass", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ImportIndex(enc, ""); err != ErrVaultLocked {
		t.Fatalf("expected ErrVaultLocked, got %v", err)
	}
	got, err = ImportIndex(enc, "pass")
	if err != nil {
		t.Fatal(err)
	}
	if got.AccountID != "42" || got.Version != 3 {
		t.Fatalf("got %+v", got)
	}
	if _, err := ImportIndex(enc, "wrong"); err == nil {
		t.Fatal("expected wrong password error")
	}
}

func TestAutoUnzip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "page.html")
	if err := os.WriteFile(src, []byte("<html>test</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath, _, err := archive.CreateSingleZip(src, "desc")
	if err != nil {
		t.Fatal(err)
	}
	outZip := filepath.Join(dir, "page.html.zip")
	if err := os.Rename(zipPath, outZip); err != nil {
		t.Fatal(err)
	}
	fs := &FileService{}
	out, extracted, err := fs.AutoUnzip(outZip)
	if err != nil {
		t.Fatal(err)
	}
	if !extracted {
		t.Fatal("expected extraction")
	}
	data, _ := os.ReadFile(out)
	if string(data) != "<html>test</html>" {
		t.Fatalf("content = %q", data)
	}
	if _, err := os.Stat(outZip); !os.IsNotExist(err) {
		t.Fatal("zip should be deleted after extraction")
	}
}

func TestDownloadEntryPrivacy(t *testing.T) {
	plain := []byte("secret 隐私内容")
	enc, err := vault.Encrypt("pass", plain)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(enc)
	}))
	defer srv.Close()
	fs := &FileService{Downloader: download.New()}
	saveDir := t.TempDir()
	entry := model.IndexEntry{
		ID:         "x",
		Name:       "secret.txt",
		RemotePath: "42/.vault/hash",
		Bucket:     srv.URL,
		Privacy:    true,
		SHA256:     sha256Hex(plain),
		UploadedAt: time.Now(),
	}
	out, err := fs.DownloadEntry(context.Background(), entry, saveDir, "pass", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	if string(data) != string(plain) {
		t.Fatalf("content = %q", data)
	}
	if _, err := fs.DownloadEntry(context.Background(), entry, saveDir, "", nil); err != ErrVaultLocked {
		t.Fatalf("expected ErrVaultLocked, got %v", err)
	}
}

func TestDetectLatestIndexVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/922/42/index.1.json", "/922/42/index.2.json":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	fs := &FileService{Downloader: &download.Client{HTTP: srv.Client()}}
	version, err := fs.DetectLatestIndexVersion(context.Background(), srv.URL+"/922/", "42", 10)
	if err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("version = %d", version)
	}
	// 一个都不存在时应返回错误。
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv2.Close()
	fs2 := &FileService{Downloader: &download.Client{HTTP: srv2.Client()}}
	if _, err := fs2.DetectLatestIndexVersion(context.Background(), srv2.URL+"/922/", "42", 10); err == nil {
		t.Fatal("expected not found error")
	}
}

func TestDownloadEntryPrivacyCompressed(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "page.html")
	plain := []byte("<html>zipped privacy</html>")
	if err := os.WriteFile(src, plain, 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath, _, err := archive.CreateSingleZip(src, "desc")
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, _ := os.ReadFile(zipPath)
	os.Remove(zipPath)
	enc, err := vault.Encrypt("pass", zipBytes)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(enc)
	}))
	defer srv.Close()
	fs := &FileService{Downloader: download.New()}
	saveDir := t.TempDir()
	entry := model.IndexEntry{
		ID:         "x",
		Name:       "page.html",
		RemotePath: "42/.vault/hash",
		Bucket:     srv.URL,
		Privacy:    true,
		Compressed: true,
		SHA256:     sha256Hex(plain),
		UploadedAt: time.Now(),
	}
	out, err := fs.DownloadEntry(context.Background(), entry, saveDir, "pass", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	if string(data) != string(plain) {
		t.Fatalf("content = %q", data)
	}
}
