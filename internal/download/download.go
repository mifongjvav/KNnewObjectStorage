package download

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"KNnewObjectStorage/internal/fsutil"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

const UserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36"

// Progress 报告已下载字节数；total 为 0 表示未知。
type Progress func(received, total int64)

// Client 先尝试直接 HTTP 下载，遇到 WAF 时回退到无头 Chrome。
type Client struct {
	HTTP      *http.Client
	UserAgent string
}

func New() *Client {
	return &Client{
		HTTP: &http.Client{
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				MaxIdleConns:        10,
				IdleConnTimeout:     60 * time.Second,
				TLSHandshakeTimeout: 20 * time.Second,
			},
		},
		UserAgent: UserAgent,
	}
}

var errNeedBrowser = errors.New("需要浏览器验证")

// Download 下载 targetURL 到 dest（调用方应保证 dest 不冲突）。
func (c *Client) Download(ctx context.Context, targetURL, dest string, progress Progress) error {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	httpErr := c.httpGet(ctx, targetURL, dest, progress)
	if httpErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if strings.Contains(strings.ToLower(httpErr.Error()), "404") {
		return httpErr
	}
	browserErr := c.browserDownload(ctx, targetURL, dest, progress)
	if browserErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("直接下载失败: %v；浏览器下载失败: %v", httpErr, browserErr)
}

func (c *Client) httpGet(ctx context.Context, targetURL, dest string, progress Progress) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if u, err := url.Parse(targetURL); err == nil {
		req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("文件不存在 (HTTP 404)")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") && !looksLikeHTMLFile(targetURL) {
		return errNeedBrowser
	}
	br := bufio.NewReaderSize(resp.Body, 32<<10)
	if strings.Contains(ct, "text/html") {
		head, _ := br.Peek(4096)
		low := strings.ToLower(string(head))
		if strings.Contains(low, "aliyun_waf") || strings.Contains(low, "captcha") ||
			strings.Contains(low, "验证") || strings.Contains(low, "just a moment") {
			return errNeedBrowser
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	part := dest + ".part"
	out, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	success := false
	defer func() {
		_ = out.Close()
		if !success {
			_ = os.Remove(part)
		}
	}()
	total := resp.ContentLength
	if total < 0 {
		total = 0
	}
	progress(0, total)
	buf := make([]byte, 128<<10)
	var received int64
	for {
		n, readErr := br.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			received += int64(n)
			progress(received, total)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
	}
	if received == 0 {
		return errors.New("下载内容为空")
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(part, dest); err != nil {
		// 跨盘或被占用时退回复制。
		if _, copyErr := fsutil.CopyFile(part, dest); copyErr != nil {
			return fmt.Errorf("保存文件失败: %w", err)
		}
		_ = os.Remove(part)
	}
	success = true
	return nil
}

func looksLikeHTMLFile(rawurl string) bool {
	u, err := url.Parse(rawurl)
	if err != nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(u.Path))
	return ext == ".html" || ext == ".htm" || ext == ".xhtml" || ext == ".shtml"
}

type downloadOutcome struct {
	path string
	err  error
}

func (c *Client) browserDownload(ctx context.Context, targetURL, dest string, progress Progress) error {
	tmpDir, err := os.MkdirTemp("", "knos-chrome-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.UserAgent(c.UserAgent),
	)
	if p := os.Getenv("KNOS_CHROME_PATH"); p != "" {
		opts = append(opts, chromedp.ExecPath(p))
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	bctx, cancelTimeout := context.WithTimeout(browserCtx, 10*time.Minute)
	defer cancelTimeout()

	completed := make(chan string, 4)
	started := make(chan struct{}, 4)
	var lastTotal int64
	chromedp.ListenTarget(bctx, func(ev interface{}) {
		e, ok := ev.(*browser.EventDownloadProgress)
		if !ok {
			return
		}
		select {
		case started <- struct{}{}:
		default:
		}
		if e.TotalBytes > 0 {
			lastTotal = int64(e.TotalBytes)
		}
		progress(int64(e.ReceivedBytes), lastTotal)
		if e.State == browser.DownloadProgressStateCompleted {
			select {
			case completed <- e.GUID:
			default:
			}
		}
	})

	navErr := chromedp.Run(bctx,
		network.Enable(),
		browser.SetDownloadBehavior(browser.SetDownloadBehaviorBehaviorAllow).
			WithDownloadPath(tmpDir).
			WithEventsEnabled(true),
		chromedp.Navigate(targetURL),
	)
	if navErr != nil {
		low := strings.ToLower(navErr.Error())
		if strings.Contains(low, "exec:") || strings.Contains(low, "executable file not found") ||
			strings.Contains(low, "could not find") || strings.Contains(low, "chrome not found") {
			return fmt.Errorf("启动浏览器下载失败: %w", navErr)
		}
		// 其他导航错误（例如 WAF 页面）仍尝试用 fetch 方式下载。
	}

	// 如果直接导航触发了下载，等待其完成。
	if waitStarted(started, 6*time.Second, bctx) {
		return collectBrowserFile(bctx, tmpDir, dest, completed, 8*time.Minute, progress)
	}

	// 对于 JSON、图片等会被浏览器直接显示的文件，使用 fetch + Blob 触发下载。
	jsErr := c.fetchAndDownload(bctx, targetURL, tmpDir)
	if jsErr != nil {
		if waitStarted(started, 3*time.Second, bctx) {
			return collectBrowserFile(bctx, tmpDir, dest, completed, 8*time.Minute, progress)
		}
		return fmt.Errorf("浏览器内下载失败: %w", jsErr)
	}
	return collectBrowserFile(bctx, tmpDir, dest, completed, 8*time.Minute, progress)
}

func waitStarted(ch chan struct{}, d time.Duration, ctx context.Context) bool {
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return false
	}
}

func (c *Client) fetchAndDownload(ctx context.Context, targetURL, tmpDir string) error {
	u, err := url.Parse(targetURL)
	if err != nil {
		return err
	}
	name := filepath.Base(u.Path)
	if name == "" || name == "." || name == "/" {
		name = "knos_download"
	}
	name = strings.ReplaceAll(name, `"`, "_")
	urlJSON, _ := json.Marshal(targetURL)
	nameJSON, _ := json.Marshal(name)
	js := fmt.Sprintf(`(async () => {
		const url = %s;
		const a = document.createElement('a');
		a.download = %s;
		const resp = await fetch(url, {credentials: 'include', cache: 'no-store'});
		if (!resp.ok) throw new Error('HTTP ' + resp.status);
		const blob = await resp.blob();
		if (!blob || blob.size === 0) throw new Error('empty body');
		a.href = URL.createObjectURL(blob);
		document.body.appendChild(a);
		a.click();
		setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 120000);
		return blob.size;
	})()`, urlJSON, nameJSON)
	var size int64
	return chromedp.Run(ctx, chromedp.Evaluate(js, &size, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithAwaitPromise(true)
	}))
}

func collectBrowserFile(ctx context.Context, tmpDir, dest string, completed chan string, timeout time.Duration, progress Progress) error {
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-completed:
			if path, err := waitForStableFile(tmpDir, time.Now().Add(60*time.Second)); err != nil {
				return err
			} else {
				return moveBrowserFile(path, dest)
			}
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if time.Now().After(deadline) {
			return errors.New("浏览器下载超时")
		}
		// 有时 Chrome 不发送 completed 事件，直接观察文件目录。
		if path, err := waitForStableFile(tmpDir, time.Now().Add(2*time.Second)); err == nil {
			return moveBrowserFile(path, dest)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func waitForStableFile(dir string, deadline time.Time) (string, error) {
	var lastPath string
	var lastSize int64 = -1
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		var candidate string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".crdownload") || strings.HasSuffix(name, ".tmp") {
				continue
			}
			candidate = filepath.Join(dir, name)
		}
		if candidate != "" {
			info, err := os.Stat(candidate)
			if err == nil && info.Size() > 0 {
				if candidate == lastPath && info.Size() == lastSize {
					return candidate, nil
				}
				lastPath, lastSize = candidate, info.Size()
			}
		}
		if time.Now().After(deadline) {
			if candidate == "" {
				return "", errors.New("浏览器下载目录为空，可能被 WAF 拦截")
			}
			return "", errors.New("浏览器下载未完成")
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func moveBrowserFile(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dest); err == nil {
		return nil
	}
	if _, err := fsutil.CopyFile(src, dest); err != nil {
		return fmt.Errorf("保存下载文件失败: %w", err)
	}
	return nil
}

// Exists 检查远端对象是否存在（用于探测 index.N.json 版本）。
func (c *Client) Exists(ctx context.Context, targetURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, targetURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "*/*")
	if u, err := url.Parse(targetURL); err == nil {
		req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	case http.StatusForbidden, http.StatusMethodNotAllowed:
		// 某些 WAF/CDN 不支持 HEAD，用 Range GET 再试一次。
		return c.existsByRange(ctx, targetURL)
	default:
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
}

func (c *Client) existsByRange(ctx context.Context, targetURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Range", "bytes=0-0")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
}

// BuildURL 把 bucket 与相对路径拼接成下载地址。
func BuildURL(bucket, relPath string) (string, error) {
	relPath = strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	relPath = strings.TrimLeft(relPath, "/")
	if relPath == "" {
		return "", errors.New("文件路径为空")
	}
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		return "", errors.New("bucket 地址为空")
	}
	if !strings.Contains(bucket, "://") {
		bucket = "https://" + bucket
	}
	u, err := url.Parse(bucket)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("bucket 地址无效: %s", bucket)
	}
	relPath = strings.TrimLeft(relPath, "/")
	base := strings.Trim(u.Path, "/")
	switch {
	case base == "":
		u.Path = "/" + relPath
	case relPath == base || strings.HasPrefix(relPath, base+"/"):
		u.Path = "/" + relPath
	default:
		u.Path = "/" + base + "/" + relPath
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}
