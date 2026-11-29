package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"KNnewObjectStorage/internal/model"
)

func TestHistoryAuthorMemory(t *testing.T) {
	dir := t.TempDir()
	defaults := model.Settings{Bucket: model.DefaultBucket, DownloadDir: dir, PrivacyDir: dir}
	st, err := Open(dir, defaults)
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Now().Add(-time.Hour)
	_ = st.AddHistory(model.HistoryEntry{Author: "100", Filename: "a.zip", Bucket: "b", Time: t1})
	_ = st.AddHistory(model.HistoryEntry{Author: "200", Filename: "b.zip", Bucket: "b", Time: time.Now()})
	// 重复作者+文件应去重并更新时间
	_ = st.AddHistory(model.HistoryEntry{Author: "100", Filename: "a.zip", Bucket: "b", LocalPath: "x", Time: time.Now()})
	if got := st.AuthorOptions(); len(got) != 2 || got[0] != "100" || got[1] != "200" {
		t.Fatalf("author options = %v", got)
	}
	if author, _ := st.AuthorForFile("a.zip"); author != "100" {
		t.Fatalf("author for a.zip = %q", author)
	}
	if files := st.FilenameOptions("100"); len(files) != 1 || files[0] != "a.zip" {
		t.Fatalf("files for 100 = %v", files)
	}
	if h := st.KnownFile("100", "a.zip"); h == nil || h.LocalPath != "x" {
		t.Fatalf("known file = %+v", h)
	}
}

func TestAccountsAndActive(t *testing.T) {
	dir := t.TempDir()
	defaults := model.Settings{Bucket: model.DefaultBucket, DownloadDir: dir, PrivacyDir: dir}
	st, err := Open(dir, defaults)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.AddOrUpdateAccount(model.Account{UserID: "1", Token: "t1", Nickname: "a"})
	_ = st.AddOrUpdateAccount(model.Account{UserID: "2", Token: "t2", Nickname: "b"})
	if st.ActiveID() != "2" {
		t.Fatalf("active = %s", st.ActiveID())
	}
	if err := st.SetActiveAccount("1"); err != nil {
		t.Fatal(err)
	}
	if st.ActiveAccount() == nil || st.ActiveAccount().UserID != "1" {
		t.Fatal("active account mismatch")
	}
	_ = st.AddOrUpdateAccount(model.Account{UserID: "2", Token: "t2new", Nickname: "b2"})
	if st.ActiveID() != "2" {
		t.Fatalf("AddOrUpdate should activate, got %s", st.ActiveID())
	}
	if err := st.RemoveAccount("2"); err != nil {
		t.Fatal(err)
	}
	if st.ActiveID() != "1" {
		t.Fatalf("after remove active = %s", st.ActiveID())
	}
}

func TestMergeIndex(t *testing.T) {
	local := model.NewLocalIndex("42")
	local.NextVersion = 3
	e1 := model.IndexEntry{ID: "aaaaaaaa", Name: "a.zip", RemotePath: "42/a.zip", Description: "old", UploadedAt: time.Now().Add(-time.Hour)}
	e2 := model.IndexEntry{ID: "bbbbbbbb", Name: "b.zip", RemotePath: "42/b.zip", Description: "remote", UploadedAt: time.Now()}
	local.Entries = []model.IndexEntry{e1}
	src := model.IndexFile{
		Format:    model.IndexFormat,
		Schema:    model.IndexSchema,
		AccountID: "42",
		Version:   7,
		Entries:   []model.IndexEntry{e1, e2},
	}
	added, err := MergeIndex(local, src)
	if err != nil {
		t.Fatal(err)
	}
	if added != 1 {
		t.Fatalf("added = %d", added)
	}
	if local.RemoteVersion != 7 || local.NextVersion != 8 {
		t.Fatalf("versions = remote %d next %d", local.RemoteVersion, local.NextVersion)
	}
	if len(local.Entries) != 2 {
		t.Fatalf("entries = %d", len(local.Entries))
	}
	if e := local.FindByID("aaaaaaaa"); e == nil || e.Description != "old" {
		t.Fatalf("existing description should be preserved: %+v", e)
	}
	if e := local.FindByID("bbbbbbbb"); e == nil || e.Description != "remote" {
		t.Fatalf("new entry missing")
	}
	if _, err := MergeIndex(local, model.IndexFile{Format: model.IndexFormat, AccountID: "other"}); err == nil {
		t.Fatal("expected account mismatch error")
	}
}

func TestActiveIDFallback(t *testing.T) {
	dir := t.TempDir()
	if err := writeJSON(filepath.Join(dir, "accounts.json"), model.AccountsFile{
		ActiveID: "missing",
		Accounts: []model.Account{
			{UserID: "1", Token: "t1"},
			{UserID: "2", Token: "t2"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	defaults := model.Settings{Bucket: model.DefaultBucket, DownloadDir: dir, PrivacyDir: dir}
	st, err := Open(dir, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveID() != "1" {
		t.Fatalf("active = %q, want fallback 1", st.ActiveID())
	}
}

func TestIndexStorePersistenceAndCorruption(t *testing.T) {
	dir := t.TempDir()
	idxStore, err := NewIndexStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	idx := model.NewLocalIndex("123")
	idx.Entries = append(idx.Entries, model.IndexEntry{ID: "x", Name: "a", RemotePath: "123/a", UploadedAt: time.Now()})
	idx.NextVersion = 4
	if err := idxStore.Save(idx); err != nil {
		t.Fatal(err)
	}
	loaded, err := idxStore.Load("123")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.NextVersion != 4 || len(loaded.Entries) != 1 {
		t.Fatalf("loaded = %+v", loaded)
	}
	// 损坏文件应被备份并返回空索引
	if err := writeCorrupt(filepath.Join(dir, "indexes", "bad.json")); err != nil {
		t.Fatal(err)
	}
	empty, err := idxStore.Load("bad")
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Entries) != 0 || empty.NextVersion != 1 {
		t.Fatalf("bad index = %+v", empty)
	}
}

func writeCorrupt(path string) error {
	return os.WriteFile(path, []byte("{not json"), 0o644)
}
