package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"KNnewObjectStorage/internal/archive"
	"KNnewObjectStorage/internal/codemao"
	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/store"
	"KNnewObjectStorage/internal/vault"
)

type fakeQiniu struct {
	mu      sync.Mutex
	objects map[string][]byte
	counts  map[string]int
}

func newFakeQiniu() *fakeQiniu {
	return &fakeQiniu{objects: map[string][]byte{}, counts: map[string]int{}}
}

func (f *fakeQiniu) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/cdn/qi-niu/tokens/uploading", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") == "" {
			t.Error("missing authorization header")
		}
		requested := r.URL.Query().Get("filePaths")
		if requested == "" {
			t.Error("missing filePaths")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tokens": []map[string]string{{
				"token":     "upload-token",
				"file_path": "922/" + requested,
			}},
			"bucket_url": "https://cdn.test/",
		})
	})
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
			http.Error(w, "bad form", 400)
			return
		}
		if r.FormValue("token") != "upload-token" {
			t.Errorf("unexpected token %q", r.FormValue("token"))
		}
		key := r.FormValue("key")
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("FormFile: %v", err)
			http.Error(w, "bad file", 400)
			return
		}
		data, _ := io.ReadAll(file)
		_ = file.Close()

		f.mu.Lock()
		defer f.mu.Unlock()
		if _, exists := f.objects[key]; exists {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 614, "error": "file exists"})
			return
		}
		f.objects[key] = data
		f.counts[key]++
		_ = json.NewEncoder(w).Encode(map[string]any{"key": key, "hash": "fakehash"})
	})
	return mux
}

func (f *fakeQiniu) get(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.objects[key]...)
}

func (f *fakeQiniu) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[key]
}

func setupUploader(t *testing.T) (*Uploader, *store.Store, *store.IndexStore, *fakeQiniu) {
	t.Helper()
	dir := t.TempDir()
	defaults := model.Settings{
		Bucket:       "cdn.test/922/",
		DownloadDir:  dir,
		PrivacyDir:   dir,
		IndexEnabled: true,
		AutoZip:      true,
		AutoUnzip:    true,
	}
	st, err := store.Open(dir, defaults)
	if err != nil {
		t.Fatal(err)
	}
	idxStore, err := store.NewIndexStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeQiniu()
	srv := httptest.NewServer(fake.handler(t))
	t.Cleanup(srv.Close)
	u := NewUploader(st, idxStore)
	u.ClientFactory = func(token, userID string) *codemao.Client {
		c := codemao.NewClient(token, userID)
		c.OpenBase = srv.URL
		c.UploadURL = srv.URL + "/upload"
		return c
	}
	return u, st, idxStore, fake
}

func testAccount() model.Account {
	return model.Account{UserID: "42", Token: "user-token", Nickname: "tester"}
}

func TestUploadCanonicalPathDedupAndIndex(t *testing.T) {
	u, _, idxStore, fake := setupUploader(t)
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := UploadOptions{
		Account:      testAccount(),
		FilePath:     src,
		Description:  "first",
		IndexEnabled: true,
		AutoZip:      true,
		MaxBytes:     10 << 20,
	}
	res, err := u.Upload(context.Background(), opts)
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if res.RemotePath != "922/42/a.txt" {
		t.Fatalf("remote path = %q", res.RemotePath)
	}
	if res.URL != "https://cdn.test/922/42/a.txt" {
		t.Fatalf("url = %q", res.URL)
	}
	if res.IndexVersion != 1 {
		t.Fatalf("index version = %d", res.IndexVersion)
	}
	if fake.count("922/42/a.txt") != 1 {
		t.Fatal("file should be uploaded once")
	}
	idx, err := idxStore.Load("42")
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Entries) != 1 || idx.Entries[0].RemotePath != "922/42/a.txt" || idx.Entries[0].Description != "first" {
		t.Fatalf("index = %+v", idx)
	}
	if idx.RemoteVersion != 1 || idx.NextVersion != 2 {
		t.Fatalf("versions = %d / %d", idx.RemoteVersion, idx.NextVersion)
	}
	indexData := fake.get("922/42/index.1.json")
	var remoteIndex model.IndexFile
	if err := json.Unmarshal(indexData, &remoteIndex); err != nil {
		t.Fatalf("index JSON: %v", err)
	}
	if remoteIndex.Version != 1 || len(remoteIndex.Entries) != 1 || remoteIndex.Entries[0].RemotePath != "922/42/a.txt" {
		t.Fatalf("remote index = %+v", remoteIndex)
	}

	// 再次上传相同文件：应复用，不重复上传文件，只生成新的索引版本。
	res2, err := u.Upload(context.Background(), opts)
	if err != nil {
		t.Fatalf("Upload second: %v", err)
	}
	if !res2.Reused {
		t.Fatal("second upload should be reused")
	}
	if fake.count("922/42/a.txt") != 1 {
		t.Fatal("file should not be uploaded twice")
	}
	if fake.get("922/42/index.2.json") == nil {
		t.Fatal("index.2.json should be uploaded")
	}
	idx, _ = idxStore.Load("42")
	if len(idx.Entries) != 1 || idx.RemoteVersion != 2 || idx.NextVersion != 3 {
		t.Fatalf("index after second = %+v", idx)
	}
}

func TestUploadAutoZipCanonical(t *testing.T) {
	u, _, idxStore, fake := setupUploader(t)
	src := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(src, []byte("<h1>hello</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := u.Upload(context.Background(), UploadOptions{
		Account:      testAccount(),
		FilePath:     src,
		Description:  "page",
		IndexEnabled: true,
		AutoZip:      true,
		MaxBytes:     10 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compressed {
		t.Fatal("should be compressed")
	}
	if res.RemotePath != "922/42/page.html.zip" {
		t.Fatalf("remote path = %q", res.RemotePath)
	}
	zipBytes := fake.get(res.RemotePath)
	if len(zipBytes) == 0 {
		t.Fatal("zip not uploaded")
	}
	zipPath := filepath.Join(t.TempDir(), "payload.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := archive.ReadMeta(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.OriginalName != "page.html" || meta.Description != "page" {
		t.Fatalf("meta = %+v", meta)
	}
	idx, _ := idxStore.Load("42")
	if len(idx.Entries) != 1 || !idx.Entries[0].Compressed || idx.Entries[0].Name != "page.html" {
		t.Fatalf("index = %+v", idx)
	}
}

func TestUploadPrivacyEncrypted(t *testing.T) {
	u, _, idxStore, fake := setupUploader(t)
	src := filepath.Join(t.TempDir(), "secret.txt")
	content := []byte("top secret 中文")
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	pass := "test-pass"
	res, err := u.Upload(context.Background(), UploadOptions{
		Account:      testAccount(),
		FilePath:     src,
		Description:  "secret desc",
		Privacy:      true,
		Passphrase:   pass,
		IndexEnabled: true,
		AutoZip:      true,
		MaxBytes:     10 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Entry.Privacy {
		t.Fatal("entry should be privacy")
	}
	if !strings.HasPrefix(res.RemotePath, "922/42/.vault/") {
		t.Fatalf("remote path = %q", res.RemotePath)
	}
	base := filepath.Base(res.RemotePath)
	if len(base) != 64 || strings.Contains(base, ".") {
		t.Fatalf("privacy filename should be a bare hash, got %q", base)
	}
	enc := fake.get(res.RemotePath)
	plain, err := vault.Decrypt(pass, enc)
	if err != nil {
		t.Fatalf("decrypt remote: %v", err)
	}
	if string(plain) != string(content) {
		t.Fatalf("plaintext = %q", plain)
	}
	if res.IndexVersion != 1 {
		t.Fatalf("index version = %d", res.IndexVersion)
	}
	indexData := fake.get("922/42/index.1.json")
	if !vault.IsEncrypted(indexData) {
		t.Fatal("index with privacy entries should be encrypted")
	}
	raw, err := vault.Decrypt(pass, indexData)
	if err != nil {
		t.Fatalf("decrypt index: %v", err)
	}
	var remoteIndex model.IndexFile
	if err := json.Unmarshal(raw, &remoteIndex); err != nil {
		t.Fatal(err)
	}
	if len(remoteIndex.Entries) != 1 || !remoteIndex.Entries[0].Privacy || remoteIndex.Entries[0].Description != "secret desc" {
		t.Fatalf("remote index = %+v", remoteIndex)
	}
	idx, _ := idxStore.Load("42")
	if len(idx.Entries) != 1 || idx.Entries[0].SHA256 == "" {
		t.Fatalf("local index = %+v", idx)
	}
	if _, err := vault.Decrypt("wrong", indexData); err == nil {
		t.Fatal("wrong password should not decrypt index")
	}
}

func TestUploadPrivacyNeedsPassword(t *testing.T) {
	u, _, _, _ := setupUploader(t)
	src := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := u.Upload(context.Background(), UploadOptions{
		Account:      testAccount(),
		FilePath:     src,
		Privacy:      true,
		IndexEnabled: true,
		AutoZip:      true,
		MaxBytes:     10 << 20,
	})
	if err != ErrVaultLocked {
		t.Fatalf("expected ErrVaultLocked, got %v", err)
	}
}

func TestUploadIndexVersionConflict(t *testing.T) {
	u, _, idxStore, fake := setupUploader(t)
	// 预置 index.1.json，模拟远端已存在。
	fake.objects["922/42/index.1.json"] = []byte("occupied")
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := u.Upload(context.Background(), UploadOptions{
		Account:      testAccount(),
		FilePath:     src,
		IndexEnabled: true,
		AutoZip:      true,
		MaxBytes:     10 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IndexVersion != 2 {
		t.Fatalf("index version = %d, want 2", res.IndexVersion)
	}
	if string(fake.get("922/42/index.1.json")) != "occupied" {
		t.Fatal("index.1 should not be overwritten")
	}
	idx, _ := idxStore.Load("42")
	if idx.RemoteVersion != 2 || idx.NextVersion != 3 {
		t.Fatalf("versions = %d / %d", idx.RemoteVersion, idx.NextVersion)
	}
}

func TestUploadNameConflictDifferentContent(t *testing.T) {
	u, _, _, fake := setupUploader(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "same.txt")
	if err := os.WriteFile(src, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := UploadOptions{
		Account:      testAccount(),
		FilePath:     src,
		IndexEnabled: true,
		AutoZip:      true,
		MaxBytes:     10 << 20,
	}
	if _, err := u.Upload(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	// 模拟远端同名但内容不同（索引里 SHA 不匹配）。
	idx, _ := u.Indexes.Load("42")
	idx.Entries[0].SHA256 = strings.Repeat("0", 64)
	_ = u.Indexes.Save(idx)
	_, err := u.Upload(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "内容不同") {
		t.Fatalf("expected content conflict, got %v", err)
	}
	if fake.count("922/42/same.txt") != 1 {
		t.Fatal("should not upload conflicting file")
	}
}
