package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"KNnewObjectStorage/internal/archive"
	"KNnewObjectStorage/internal/codemao"
	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/store"
	"KNnewObjectStorage/internal/vault"
)

var (
	ErrVaultLocked  = errors.New("隐私密码未解锁，无法加密或同步索引")
	ErrRemoteExists = errors.New("远端已存在同名文件")
)

// Uploader 负责压缩、加密、上传与索引同步。
type Uploader struct {
	Store   *store.Store
	Indexes *store.IndexStore
	// ClientFactory 用于测试时注入自定义 API 地址；生产环境留空。
	ClientFactory func(token, userID string) *codemao.Client
	indexMu       sync.Mutex
}

func NewUploader(st *store.Store, idx *store.IndexStore) *Uploader {
	return &Uploader{Store: st, Indexes: idx}
}

func (u *Uploader) client(token, userID string) *codemao.Client {
	if u.ClientFactory != nil {
		return u.ClientFactory(token, userID)
	}
	return codemao.NewClient(token, userID)
}

type UploadOptions struct {
	Account      model.Account
	FilePath     string
	Description  string
	Privacy      bool
	Passphrase   string
	IndexEnabled bool
	AutoZip      bool
	MaxBytes     int64
	Progress     func(string)
}

type UploadResult struct {
	Entry        model.IndexEntry
	URL          string
	RemotePath   string
	Reused       bool
	Compressed   bool
	IndexVersion int
	IndexWarning string
}

func (u *Uploader) Upload(ctx context.Context, opts UploadOptions) (*UploadResult, error) {
	if opts.Progress == nil {
		opts.Progress = func(string) {}
	}
	if strings.TrimSpace(opts.Account.Token) == "" || strings.TrimSpace(opts.Account.UserID) == "" {
		return nil, errors.New("请先登录账号")
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = model.ServerMaxUploadSize
	}
	if opts.Privacy {
		return u.uploadPrivacy(ctx, opts)
	}
	return u.uploadNormal(ctx, opts)
}

func (u *Uploader) uploadNormal(ctx context.Context, opts UploadOptions) (*UploadResult, error) {
	st := u.Store.Settings()
	filePath := opts.FilePath
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	if info.IsDir() {
		return nil, errors.New("不能上传文件夹")
	}
	name := filepath.Base(filePath)
	hasForbidden := IsForbiddenExt(name)
	size := info.Size()

	if hasForbidden && !opts.AutoZip {
		return nil, fmt.Errorf("文件类型 %s 可能被服务端禁止上传，请启用“自动 ZIP 压缩”", filepath.Ext(name))
	}
	if size > opts.MaxBytes && !opts.AutoZip {
		return nil, fmt.Errorf("文件超过大小限制（%d 字节），请启用自动 ZIP 压缩", opts.MaxBytes)
	}

	var data []byte
	var sha string
	var compressed bool
	var remoteName string

	needZip := opts.AutoZip && (hasForbidden || size > opts.MaxBytes)
	if needZip {
		opts.Progress("正在压缩 " + name + " ...")
		zipPath, meta, err := archive.CreateSingleZip(filePath, opts.Description)
		if err != nil {
			return nil, err
		}
		defer os.Remove(zipPath)
		zipData, err := os.ReadFile(zipPath)
		if err != nil {
			return nil, fmt.Errorf("读取压缩结果失败: %w", err)
		}
		if int64(len(zipData)) > opts.MaxBytes {
			return nil, fmt.Errorf("压缩后仍然超过大小限制（%d 字节）", len(zipData))
		}
		data = zipData
		sha = meta.SHA256
		size = meta.Size
		compressed = true
		remoteName = name + ".zip"
	} else {
		if size > opts.MaxBytes {
			return nil, fmt.Errorf("文件超过大小限制（%d 字节）", opts.MaxBytes)
		}
		data, err = os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("读取文件失败: %w", err)
		}
		sum := sha256.Sum256(data)
		sha = hex.EncodeToString(sum[:])
		remoteName = name
	}

	requestedPath := opts.Account.UserID + "/" + remoteName
	client := u.client(opts.Account.Token, opts.Account.UserID)
	opts.Progress("正在获取上传凭证 ...")
	info2, err := client.UploadToken(ctx, requestedPath)
	if err != nil {
		return nil, err
	}
	// 服务端返回的 file_path 是真正的七牛 key（默认带 922/ 前缀）。
	canonicalPath := strings.TrimLeft(strings.TrimSpace(info2.Key), "/")
	if canonicalPath == "" {
		canonicalPath = requestedPath
	}
	idx, err := u.Indexes.Load(opts.Account.UserID)
	if err != nil {
		return nil, err
	}
	if existing := idx.FindByRemote(canonicalPath); existing != nil {
		if existing.SHA256 == "" || existing.SHA256 == sha {
			res := &UploadResult{
				Entry:      *existing,
				RemotePath: canonicalPath,
				URL:        codemao.RemoteURL(firstNonEmpty(info2.BucketURL, existing.Bucket, st.Bucket), canonicalPath),
				Reused:     true,
				Compressed: existing.Compressed,
			}
			if opts.Description != "" && existing.Description != opts.Description {
				existing.Description = opts.Description
				res.Entry = *existing
			}
			u.completeUpload(ctx, opts, res, existing, opts.IndexEnabled)
			return res, nil
		}
		return nil, fmt.Errorf("%w：%s（内容不同），请改名后再上传", ErrRemoteExists, remoteName)
	}

	opts.Progress(fmt.Sprintf("正在上传 %s（%s）...", remoteName, formatSize(int64(len(data)))))
	uploaded, err := client.UploadBytes(ctx, info2, remoteName, data)
	if err != nil {
		if codemao.IsFileExists(err) {
			return nil, fmt.Errorf("%w：%s，请改名后重试", ErrRemoteExists, remoteName)
		}
		return nil, err
	}
	entry := model.IndexEntry{
		ID:          newEntryID(),
		Name:        name,
		RemotePath:  uploaded.Key,
		Bucket:      firstNonEmpty(info2.BucketURL, st.Bucket),
		Size:        size,
		SHA256:      sha,
		Description: opts.Description,
		UploadedAt:  time.Now(),
		Compressed:  compressed,
	}
	res := &UploadResult{
		Entry:      entry,
		RemotePath: uploaded.Key,
		URL:        codemao.RemoteURL(entry.Bucket, uploaded.Key),
		Compressed: compressed,
	}
	u.completeUpload(ctx, opts, res, &entry, opts.IndexEnabled)
	return res, nil
}

func (u *Uploader) uploadPrivacy(ctx context.Context, opts UploadOptions) (*UploadResult, error) {
	if strings.TrimSpace(opts.Passphrase) == "" {
		return nil, ErrVaultLocked
	}
	filePath := opts.FilePath
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	if info.IsDir() {
		return nil, errors.New("不能上传文件夹")
	}
	name := filepath.Base(filePath)
	opts.Progress("正在计算哈希 " + name + " ...")
	contentSHA, size, err := hashFile(filePath)
	if err != nil {
		return nil, err
	}
	remoteHash := privacyName(contentSHA, name)
	requestedPath := opts.Account.UserID + "/.vault/" + remoteHash
	if size > opts.MaxBytes && !opts.AutoZip {
		return nil, fmt.Errorf("文件超过大小限制（%d 字节），请启用自动 ZIP 压缩", opts.MaxBytes)
	}
	st := u.Store.Settings()

	client := u.client(opts.Account.Token, opts.Account.UserID)
	opts.Progress("正在获取上传凭证 ...")
	uploadInfo, err := client.UploadToken(ctx, requestedPath)
	if err != nil {
		return nil, err
	}
	canonicalPath := strings.TrimLeft(strings.TrimSpace(uploadInfo.Key), "/")
	if canonicalPath == "" {
		canonicalPath = requestedPath
	}

	idx, err := u.Indexes.Load(opts.Account.UserID)
	if err != nil {
		return nil, err
	}
	// 同名同内容已上传过，直接复用。
	if existing := idx.FindByRemote(canonicalPath); existing != nil {
		res := &UploadResult{
			Entry:      *existing,
			RemotePath: canonicalPath,
			URL:        codemao.RemoteURL(firstNonEmpty(uploadInfo.BucketURL, existing.Bucket, st.Bucket), canonicalPath),
			Reused:     true,
			Compressed: existing.Compressed,
		}
		if opts.Description != "" && existing.Description != opts.Description {
			existing.Description = opts.Description
			res.Entry = *existing
		}
		u.completeUpload(ctx, opts, res, existing, opts.IndexEnabled)
		return res, nil
	}

	var plain []byte
	var compressed bool
	if opts.AutoZip && size+40 > opts.MaxBytes {
		opts.Progress("正在压缩隐私文件 " + name + " ...")
		zipPath, meta, err := archive.CreateSingleZip(filePath, opts.Description)
		if err != nil {
			return nil, err
		}
		plain, err = os.ReadFile(zipPath)
		os.Remove(zipPath)
		if err != nil {
			return nil, err
		}
		compressed = true
		size = meta.Size
	} else {
		plain, err = os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("读取文件失败: %w", err)
		}
	}
	opts.Progress("正在加密 " + name + " ...")
	encrypted, err := vault.Encrypt(opts.Passphrase, plain)
	if err != nil {
		return nil, err
	}
	if int64(len(encrypted)) > opts.MaxBytes {
		return nil, fmt.Errorf("加密后超过大小限制（%d 字节）", len(encrypted))
	}

	opts.Progress(fmt.Sprintf("正在上传加密文件（%s）...", formatSize(int64(len(encrypted)))))
	uploaded, err := client.UploadBytes(ctx, uploadInfo, remoteHash, encrypted)
	if err != nil {
		if codemao.IsFileExists(err) {
			// 哈希名相同说明远端已有同一内容，视为复用。
			uploaded = &codemao.UploadResult{
				Key:       canonicalPath,
				BucketURL: uploadInfo.BucketURL,
				URL:       codemao.RemoteURL(firstNonEmpty(uploadInfo.BucketURL, st.Bucket), canonicalPath),
			}
		} else {
			return nil, err
		}
	}
	entry := model.IndexEntry{
		ID:          newEntryID(),
		Name:        name,
		RemotePath:  uploaded.Key,
		Bucket:      firstNonEmpty(uploadInfo.BucketURL, st.Bucket),
		Size:        size,
		SHA256:      contentSHA,
		Description: opts.Description,
		UploadedAt:  time.Now(),
		Privacy:     true,
		Compressed:  compressed,
	}
	res := &UploadResult{
		Entry:      entry,
		RemotePath: uploaded.Key,
		URL:        codemao.RemoteURL(entry.Bucket, uploaded.Key),
		Compressed: compressed,
	}
	u.completeUpload(ctx, opts, res, &entry, opts.IndexEnabled)
	return res, nil
}

// completeUpload 在索引锁内合并条目并同步索引。
func (u *Uploader) completeUpload(ctx context.Context, opts UploadOptions, res *UploadResult, entry *model.IndexEntry, autoSync bool) {
	u.indexMu.Lock()
	defer u.indexMu.Unlock()

	idx, err := u.Indexes.Load(opts.Account.UserID)
	if err != nil {
		res.IndexWarning = err.Error()
		return
	}
	if existing := idx.FindByRemote(entry.RemotePath); existing != nil {
		if entry.Description != "" {
			existing.Description = entry.Description
		}
		existing.Name = entry.Name
		existing.Size = entry.Size
		existing.SHA256 = entry.SHA256
		existing.Bucket = entry.Bucket
		existing.Compressed = existing.Compressed || entry.Compressed
		res.Entry = *existing
	} else {
		idx.Entries = append(idx.Entries, *entry)
		res.Entry = *entry
	}
	if err := u.Indexes.Save(idx); err != nil {
		res.IndexWarning = "保存本地索引失败: " + err.Error()
		return
	}
	if !autoSync {
		return
	}
	version, err := u.uploadIndexLocked(ctx, opts.Account, idx, opts.Passphrase, opts.Progress)
	if err != nil {
		if errors.Is(err, ErrVaultLocked) {
			res.IndexWarning = "索引未同步：请先在隐私模式解锁密码（索引中含隐私文件）"
		} else {
			res.IndexWarning = "索引同步失败（文件已上传）：" + err.Error()
		}
		return
	}
	res.IndexVersion = version
}

// SyncIndex 手动把本地索引上传为新的 index.N.json。
func (u *Uploader) SyncIndex(ctx context.Context, account model.Account, passphrase string, progress func(string)) (int, error) {
	if progress == nil {
		progress = func(string) {}
	}
	u.indexMu.Lock()
	defer u.indexMu.Unlock()
	idx, err := u.Indexes.Load(account.UserID)
	if err != nil {
		return 0, err
	}
	return u.uploadIndexLocked(ctx, account, idx, passphrase, progress)
}

func (u *Uploader) uploadIndexLocked(ctx context.Context, account model.Account, idx *model.LocalIndex, passphrase string, progress func(string)) (int, error) {
	if idx.NextVersion < 1 {
		idx.NextVersion = 1
	}
	if idx.NextVersion <= idx.RemoteVersion {
		idx.NextVersion = idx.RemoteVersion + 1
	}
	client := u.client(account.Token, account.UserID)
	for attempt := 0; attempt < 50; attempt++ {
		version := idx.NextVersion
		if version < 1 {
			version = 1
		}
		export := store.ExportIndex(idx, version)
		raw, err := json.Marshal(export)
		if err != nil {
			return 0, err
		}
		if idx.HasPrivacy() {
			if strings.TrimSpace(passphrase) == "" {
				return 0, ErrVaultLocked
			}
			raw, err = vault.Encrypt(passphrase, raw)
			if err != nil {
				return 0, err
			}
		}
		key := fmt.Sprintf("%s/index.%d.json", account.UserID, version)
		progress(fmt.Sprintf("正在同步索引 index.%d.json ...", version))
		info, err := client.UploadToken(ctx, key)
		if err != nil {
			if codemao.IsFileExists(err) {
				idx.NextVersion = version + 1
				_ = u.Indexes.Save(idx)
				continue
			}
			return 0, err
		}
		_, err = client.UploadBytes(ctx, info, fmt.Sprintf("index.%d.json", version), raw)
		if err != nil {
			if codemao.IsFileExists(err) {
				idx.NextVersion = version + 1
				_ = u.Indexes.Save(idx)
				continue
			}
			return 0, err
		}
		idx.RemoteVersion = version
		idx.NextVersion = version + 1
		if err := u.Indexes.Save(idx); err != nil {
			return version, fmt.Errorf("索引已上传但本地版本保存失败: %w", err)
		}
		return version, nil
	}
	return 0, errors.New("索引版本冲突过多，同步失败")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func privacyName(contentSHA, name string) string {
	sum := sha256.Sum256([]byte(contentSHA + "\x00" + name))
	return hex.EncodeToString(sum[:])
}

func newEntryID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

var forbiddenExts = map[string]bool{
	".html": true, ".htm": true, ".xhtml": true, ".shtml": true,
	".py": true, ".pyw": true, ".pyc": true, ".pyo": true,
	".deb": true, ".tar": true, ".gz": true, ".tgz": true, ".tbz2": true,
	".bz2": true, ".xz": true, ".txz": true, ".7z": true, ".rar": true,
	".iso": true, ".cab": true, ".lz": true, ".lzma": true, ".zst": true, ".zstd": true,
}

// IsForbiddenExt 判断是否属于已知会被服务端拒绝的类型。
func IsForbiddenExt(name string) bool {
	return forbiddenExts[strings.ToLower(filepath.Ext(name))]
}

// ForbiddenExtensions 返回已知禁止类型的可读列表。
func ForbiddenExtensions() []string {
	out := make([]string, 0, len(forbiddenExts))
	for ext := range forbiddenExts {
		out = append(out, ext)
	}
	return out
}
