package archive

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateRestoreSingleZip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "页面.html")
	content := []byte("<h1>hello</h1> 中文内容")
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath, meta, err := CreateSingleZip(src, "测试描述")
	if err != nil {
		t.Fatalf("CreateSingleZip: %v", err)
	}
	defer os.Remove(zipPath)
	if meta.OriginalName != "页面.html" || meta.Description != "测试描述" || meta.Size != int64(len(content)) {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	if meta.Format != Format || meta.SHA256 == "" {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	read, err := ReadMeta(zipPath)
	if err != nil {
		t.Fatalf("ReadMeta: %v", err)
	}
	if read.OriginalName != meta.OriginalName {
		t.Fatalf("meta mismatch: %+v vs %+v", read, meta)
	}
	outDir := filepath.Join(dir, "out")
	out, gotMeta, err := ExtractSingleTo(zipPath, outDir)
	if err != nil {
		t.Fatalf("ExtractSingleTo: %v", err)
	}
	if gotMeta.OriginalName != meta.OriginalName {
		t.Fatalf("meta mismatch")
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("restored content mismatch")
	}
}

func TestExtractAllAndTraversal(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "test.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("a/b.txt")
	_, _ = w.Write([]byte("ok"))
	zw.Close()
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(dir, "out")
	files, err := ExtractAll(zipPath, outDir)
	if err != nil {
		t.Fatalf("ExtractAll: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	data, err := os.ReadFile(filepath.Join(outDir, "a", "b.txt"))
	if err != nil || string(data) != "ok" {
		t.Fatalf("extracted content mismatch: %v %q", err, data)
	}

	// 构造带 ../ 的恶意 ZIP
	badPath := filepath.Join(dir, "bad.zip")
	var badBuf bytes.Buffer
	bz := zip.NewWriter(&badBuf)
	bw, _ := bz.Create("../evil.txt")
	_, _ = bw.Write([]byte("evil"))
	bz.Close()
	if err := os.WriteFile(badPath, badBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractAll(badPath, filepath.Join(dir, "out2")); err == nil {
		t.Fatal("expected path traversal error")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("path traversal wrote outside destination")
	}
}

func TestReadMetaRejectsNormalZip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "normal.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("hello.txt")
	_, _ = w.Write([]byte("hello"))
	zw.Close()
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMeta(zipPath); err == nil || !strings.Contains(err.Error(), "自动生成") {
		t.Fatalf("expected ErrNotAutoZip, got %v", err)
	}
}
