package codemao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	APIBase    = "https://api.codemao.cn"
	OpenBase   = "https://open-service.codemao.cn"
	UploadBase = "https://upload.qiniup.com/"
	PID        = "65edCTyg"

	UserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36"
)

// APIError 表示服务端返回的错误。
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
	}
	return e.Message
}

// IsFileExists 判断错误是否表示远端已存在同名文件。
func IsFileExists(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "file exists") ||
		strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "已存在") ||
		strings.Contains(msg, `"code":614`) ||
		strings.Contains(msg, "614")
}

// LoginResult 是登录接口返回的必要信息。
type LoginResult struct {
	Token    string
	UserID   string
	Nickname string
	Phone    string
}

// UploadInfo 是七牛上传凭证。
type UploadInfo struct {
	Token     string
	Key       string
	BucketURL string
}

// UploadResult 是七牛返回的上传结果。
type UploadResult struct {
	Key       string
	Hash      string
	BucketURL string
	URL       string
}

func newHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 20
	transport.IdleConnTimeout = 60 * time.Second
	return &http.Client{Transport: transport}
}

var sharedHTTP = newHTTPClient()

// Login 使用账号密码登录编程猫。
func Login(ctx context.Context, identity, password string) (*LoginResult, error) {
	identity = strings.TrimSpace(identity)
	if identity == "" || password == "" {
		return nil, errors.New("请输入用户名和密码")
	}
	payload, _ := json.Marshal(map[string]string{
		"pid":      PID,
		"identity": identity,
		"password": password,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, APIBase+"/tiger/v3/web/accounts/login", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	resp, err := sharedHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接登录服务器失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var data struct {
		Auth struct {
			Token string `json:"token"`
		} `json:"auth"`
		UserInfo struct {
			ID          json.RawMessage `json:"id"`
			Nickname    string          `json:"nickname"`
			PhoneNumber string          `json:"phone_number"`
		} `json:"user_info"`
	}
	_ = json.Unmarshal(body, &data)
	if resp.StatusCode != http.StatusOK || data.Auth.Token == "" {
		return nil, &APIError{Status: resp.StatusCode, Message: apiMessage(body, "登录失败")}
	}
	uid := parseID(data.UserInfo.ID)
	if uid == "" {
		return nil, errors.New("登录成功但未获取到用户ID")
	}
	return &LoginResult{
		Token:    data.Auth.Token,
		UserID:   uid,
		Nickname: data.UserInfo.Nickname,
		Phone:    data.UserInfo.PhoneNumber,
	}, nil
}

func parseID(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return str
	}
	var num json.Number
	if err := json.Unmarshal(raw, &num); err == nil {
		return num.String()
	}
	return ""
}

func apiMessage(body []byte, fallback string) string {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err == nil {
		for _, key := range []string{"error", "message", "msg", "error_message", "description"} {
			if v, ok := m[key]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
		if v, ok := m["error_code"]; ok {
			return fmt.Sprintf("%v", v)
		}
	}
	s := strings.TrimSpace(string(body))
	if s == "" {
		return fallback
	}
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return fallback + ": " + s
}

// Client 使用一个账号的令牌调用上传相关接口。
type Client struct {
	Token     string
	UserID    string
	HTTP      *http.Client
	OpenBase  string
	UploadURL string
}

func NewClient(token, userID string) *Client {
	return &Client{
		Token:     token,
		UserID:    userID,
		HTTP:      sharedHTTP,
		OpenBase:  OpenBase,
		UploadURL: UploadBase,
	}
}

// UploadToken 获取七牛上传凭证。
func (c *Client) UploadToken(ctx context.Context, key string) (*UploadInfo, error) {
	key = strings.TrimLeft(strings.TrimSpace(key), "/")
	if key == "" {
		return nil, errors.New("上传路径为空")
	}
	escaped := escapePathForQuery(key)
	endpoint := c.OpenBase + "/cdn/qi-niu/tokens/uploading?filePaths=" + escaped + "&projectName=neko"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取上传凭证失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var data struct {
		Tokens []struct {
			Token    string `json:"token"`
			FilePath string `json:"file_path"`
		} `json:"tokens"`
		BucketURL string `json:"bucket_url"`
	}
	_ = json.Unmarshal(body, &data)
	if resp.StatusCode != http.StatusOK || len(data.Tokens) == 0 || data.Tokens[0].Token == "" {
		return nil, &APIError{Status: resp.StatusCode, Message: apiMessage(body, "获取上传凭证失败")}
	}
	info := &UploadInfo{
		Token:     data.Tokens[0].Token,
		Key:       key,
		BucketURL: strings.TrimSpace(data.BucketURL),
	}
	if fp := strings.TrimLeft(strings.TrimSpace(data.Tokens[0].FilePath), "/"); fp != "" {
		info.Key = fp
	}
	return info, nil
}

func escapePathForQuery(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		// QueryEscape 会把空格编码为 +；服务端通常都能处理，
		// 这里统一成 %20，并确保 + 被编码为 %2B。
		parts[i] = strings.ReplaceAll(url.QueryEscape(p), "+", "%20")
	}
	return strings.Join(parts, "/")
}

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("authorization", c.Token)
}

// UploadBytes 把内存中的文件上传到七牛。
func (c *Client) UploadBytes(ctx context.Context, info *UploadInfo, filename string, data []byte) (*UploadResult, error) {
	if info == nil || info.Token == "" || info.Key == "" {
		return nil, errors.New("上传凭证无效")
	}
	body, contentType, contentLength, err := multipartBody(info.Key, info.Token, filename, data)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.UploadURL, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("上传失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var result struct {
		Hash  string `json:"hash"`
		Key   string `json:"key"`
		Error string `json:"error"`
		Code  int    `json:"code"`
	}
	_ = json.Unmarshal(respBody, &result)
	if resp.StatusCode != http.StatusOK || result.Error != "" || result.Key == "" {
		return nil, &APIError{Status: resp.StatusCode, Message: apiMessage(respBody, "上传失败")}
	}
	key := strings.TrimLeft(result.Key, "/")
	u := RemoteURL(info.BucketURL, key)
	return &UploadResult{
		Key:       key,
		Hash:      result.Hash,
		BucketURL: info.BucketURL,
		URL:       u,
	}, nil
}

// multipartBody 构造 multipart 请求体，避免把大文件复制到 bytes.Buffer。
func multipartBody(key, token, filename string, data []byte) (io.Reader, string, int64, error) {
	if filename == "" {
		filename = "blob"
	}
	var head bytes.Buffer
	mw := multipart.NewWriter(&head)
	if err := mw.WriteField("key", key); err != nil {
		return nil, "", 0, err
	}
	if err := mw.WriteField("token", token); err != nil {
		return nil, "", 0, err
	}
	if _, err := mw.CreateFormFile("file", filename); err != nil {
		return nil, "", 0, err
	}
	// mw.Close() 会写入 "\r\n--boundary--\r\n"；这里手动构造尾部，
	// 从而把 head + data + tail 组合成完整请求体。
	tail := "\r\n--" + mw.Boundary() + "--\r\n"
	contentType := mw.FormDataContentType()
	reader := io.MultiReader(bytes.NewReader(head.Bytes()), bytes.NewReader(data), strings.NewReader(tail))
	length := int64(head.Len() + len(data) + len(tail))
	return reader, contentType, length, nil
}

// RemoteURL 根据 bucket 与 key 生成公开访问地址。
func RemoteURL(bucket, key string) string {
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		return key
	}
	if !strings.Contains(bucket, "://") {
		bucket = "https://" + bucket
	}
	u, err := url.Parse(bucket)
	if err != nil || u.Host == "" {
		return strings.TrimRight(bucket, "/") + "/" + strings.TrimLeft(key, "/")
	}
	key = strings.TrimLeft(key, "/")
	base := strings.Trim(u.Path, "/")
	switch {
	case base == "":
		u.Path = "/" + key
	case key == base || strings.HasPrefix(key, base+"/"):
		// key 已经包含 bucket 的路径前缀（例如 922/），避免重复。
		u.Path = "/" + key
	default:
		u.Path = "/" + base + "/" + key
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
