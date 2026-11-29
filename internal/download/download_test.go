package download

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBuildURL(t *testing.T) {
	cases := []struct {
		bucket, rel, want string
	}{
		{"creation.bcmcdn.com/922/", "157090347/main.zip", "https://creation.bcmcdn.com/922/157090347/main.zip"},
		{"https://creation.bcmcdn.com/922", "/157090347/a b.txt", "https://creation.bcmcdn.com/922/157090347/a%20b.txt"},
		{"creation.bcmcdn.com/922/", "uid/中文.txt", "https://creation.bcmcdn.com/922/uid/%E4%B8%AD%E6%96%87.txt"},
		{"creation.bcmcdn.com/922/", "922/uid/a.txt", "https://creation.bcmcdn.com/922/uid/a.txt"},
	}
	for _, c := range cases {
		got, err := BuildURL(c.bucket, c.rel)
		if err != nil {
			t.Fatalf("BuildURL(%q,%q): %v", c.bucket, c.rel, err)
		}
		if got != c.want {
			t.Fatalf("BuildURL(%q,%q) = %q want %q", c.bucket, c.rel, got, c.want)
		}
	}
	if _, err := BuildURL("", "a"); err == nil {
		t.Fatal("expected empty bucket error")
	}
}

func TestHTTPDownload(t *testing.T) {
	content := []byte("hello 下载测试")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(content)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "out.bin")
	c := New()
	var lastReceived, lastTotal int64
	err := c.Download(context.Background(), srv.URL+"/file.bin", dest, func(received, total int64) {
		lastReceived, lastTotal = received, total
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(content) {
		t.Fatalf("got %q", got)
	}
	if lastReceived != int64(len(content)) || lastTotal != int64(len(content)) {
		t.Fatalf("progress = %d/%d", lastReceived, lastTotal)
	}
}

func TestHTTPNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c := New()
	err := c.Download(context.Background(), srv.URL+"/missing", filepath.Join(t.TempDir(), "x"), nil)
	if err == nil {
		t.Fatal("expected error")
	}
}

// TestBrowserFallback 验证被“WAF HTML”拦截时能回退到无头 Chrome。
// 默认跳过，设置 KNOS_BROWSER_TEST=1 后运行。
func TestBrowserFallback(t *testing.T) {
	if os.Getenv("KNOS_BROWSER_TEST") != "1" {
		t.Skip("set KNOS_BROWSER_TEST=1 to run")
	}
	body := "<html><body>this is an inline html page served for a .bin file</body></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "file.bin")
	c := New()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := c.Download(ctx, srv.URL+"/file.bin", dest, nil); err != nil {
		t.Fatalf("browser fallback failed: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("downloaded content = %q", data)
	}
}

func TestExists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/922/42/index.1.json" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c := New()
	c.HTTP = srv.Client()
	ok, err := c.Exists(context.Background(), srv.URL+"/922/42/index.1.json")
	if err != nil || !ok {
		t.Fatalf("Exists existing = %v, %v", ok, err)
	}
	ok, err = c.Exists(context.Background(), srv.URL+"/922/42/index.2.json")
	if err != nil || ok {
		t.Fatalf("Exists missing = %v, %v", ok, err)
	}
}
