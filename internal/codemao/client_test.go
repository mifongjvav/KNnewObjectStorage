package codemao

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMultipartBody(t *testing.T) {
	content := []byte("hello 中文 content")
	body, ct, length, err := multipartBody("uid/页面.html", "tok-123", "页面.html", content)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", body)
	req.Header.Set("Content-Type", ct)
	req.ContentLength = length
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatalf("ParseMultipartForm: %v", err)
	}
	if got := req.FormValue("key"); got != "uid/页面.html" {
		t.Fatalf("key = %q", got)
	}
	if got := req.FormValue("token"); got != "tok-123" {
		t.Fatalf("token = %q", got)
	}
	f, hdr, err := req.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, _ := io.ReadAll(f)
	if string(got) != string(content) {
		t.Fatalf("content = %q", got)
	}
	if hdr.Filename != "页面.html" {
		t.Fatalf("filename = %q", hdr.Filename)
	}
	if req.ContentLength != length {
		t.Fatalf("content length = %d want %d", req.ContentLength, length)
	}
}

func TestRemoteURL(t *testing.T) {
	cases := []struct {
		bucket, key, want string
	}{
		{"creation.bcmcdn.com/922/", "157090347/main.zip", "https://creation.bcmcdn.com/922/157090347/main.zip"},
		{"https://creation.bcmcdn.com/922", "/157090347/a b.txt", "https://creation.bcmcdn.com/922/157090347/a%20b.txt"},
		{"creation.bcmcdn.com/922/", "uid/中文.txt", "https://creation.bcmcdn.com/922/uid/%E4%B8%AD%E6%96%87.txt"},
		{"creation.bcmcdn.com/922/", "922/uid/a.txt", "https://creation.bcmcdn.com/922/uid/a.txt"},
		{"https://creation.bcmcdn.com/", "922/uid/a.txt", "https://creation.bcmcdn.com/922/uid/a.txt"},
	}
	for _, c := range cases {
		if got := RemoteURL(c.bucket, c.key); got != c.want {
			t.Fatalf("RemoteURL(%q,%q) = %q, want %q", c.bucket, c.key, got, c.want)
		}
	}
}

func TestEscapePathForQuery(t *testing.T) {
	got := escapePathForQuery("uid/a b/中文+x.txt")
	want := "uid/a%20b/%E4%B8%AD%E6%96%87%2Bx.txt"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestUploadTokenAndUpload(t *testing.T) {
	var tokenPath, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/tokens/uploading"):
			tokenPath = r.URL.RawQuery
			auth = r.Header.Get("authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"tokens":[{"token":"utok","file_path":"42/demo.zip"}],"bucket_url":"creation.bcmcdn.com/922/"}`))
		case r.URL.Path == "/upload":
			_ = r.ParseMultipartForm(1 << 20)
			if r.FormValue("key") != "42/demo.zip" || r.FormValue("token") != "utok" {
				t.Errorf("bad form: key=%q token=%q", r.FormValue("key"), r.FormValue("token"))
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Errorf("file: %v", err)
			} else {
				data, _ := io.ReadAll(f)
				if string(data) != "payload" {
					t.Errorf("payload = %q", data)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"key":"42/demo.zip","hash":"abc"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient("token-x", "42")
	c.OpenBase = srv.URL
	c.UploadURL = srv.URL + "/upload"
	info, err := c.UploadToken(context.Background(), "42/demo.zip")
	if err != nil {
		t.Fatalf("UploadToken: %v", err)
	}
	if info.Token != "utok" || info.Key != "42/demo.zip" || info.BucketURL == "" {
		t.Fatalf("info = %+v", info)
	}
	if auth != "token-x" {
		t.Fatalf("authorization = %q", auth)
	}
	if !strings.Contains(tokenPath, "filePaths=42/demo.zip") || !strings.Contains(tokenPath, "projectName=neko") {
		t.Fatalf("query = %q", tokenPath)
	}
	res, err := c.UploadBytes(context.Background(), info, "demo.zip", []byte("payload"))
	if err != nil {
		t.Fatalf("UploadBytes: %v", err)
	}
	if res.Key != "42/demo.zip" || res.URL != "https://creation.bcmcdn.com/922/42/demo.zip" {
		t.Fatalf("result = %+v", res)
	}
}

func TestUploadTokenUnicodePath(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Query().Get("filePaths")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tokens":[{"token":"t","file_path":"922/` + gotPath + `"}],"bucket_url":"https://cdn.test/"}`))
	}))
	defer srv.Close()
	c := NewClient("tok", "42")
	c.OpenBase = srv.URL
	want := "42/页面 名+#.txt"
	info, err := c.UploadToken(context.Background(), want)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != want {
		t.Fatalf("server received filePaths = %q, want %q", gotPath, want)
	}
	if info.Key != "922/"+want {
		t.Fatalf("key = %q", info.Key)
	}
}

func TestIsFileExists(t *testing.T) {
	if !IsFileExists(&APIError{Message: "file exists"}) {
		t.Fatal("should detect file exists")
	}
	if !IsFileExists(&APIError{Message: `{"code":614,"error":"file exists"}`}) {
		t.Fatal("should detect 614")
	}
	if IsFileExists(&APIError{Message: "network error"}) {
		t.Fatal("false positive")
	}
}
