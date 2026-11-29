package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"KNnewObjectStorage/internal/archive"
	"KNnewObjectStorage/internal/codemao"
	"KNnewObjectStorage/internal/download"
	"KNnewObjectStorage/internal/fsutil"
	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/store"
	"KNnewObjectStorage/internal/vault"
)

// FileService 负责下载、自动解压、解密和索引导入。
type FileService struct {
	Store      *store.Store
	Downloader *download.Client
}

// DownloadRel 下载 author/filename 到 saveDir，返回本地路径。
func (s *FileService) DownloadRel(ctx context.Context, bucket, rel, saveDir string, progress download.Progress) (string, error) {
	clean, err := fsutil.SanitizeRelPath(rel)
	if err != nil {
		return "", err
	}
	targetURL, err := download.BuildURL(bucket, clean)
	if err != nil {
		return "", err
	}
	dest, err := fsutil.SafeJoin(saveDir, clean)
	if err != nil {
		return "", err
	}
	dest = fsutil.UniquePath(filepath.Dir(dest), filepath.Base(dest))
	if err := s.Downloader.Download(ctx, targetURL, dest, progress); err != nil {
		return "", err
	}
	return dest, nil
}

// AutoUnzip 如果文件是本应用自动压缩的 ZIP，就还原原始文件。
func (s *FileService) AutoUnzip(path string) (string, bool, error) {
	if !archive.IsZip(path) {
		return path, false, nil
	}
	if _, err := archive.ReadMeta(path); err != nil {
		if errors.Is(err, archive.ErrNotAutoZip) {
			return path, false, nil
		}
		return path, false, err
	}
	extracted, _, err := archive.ExtractSingleTo(path, filepath.Dir(path))
	if err != nil {
		return path, false, err
	}
	_ = os.Remove(path)
	return extracted, true, nil
}

// DetectLatestIndexVersion 依次探测 index.1.json、index.2.json……直到缺失，
// 用于在不知道远端版本号时找到最新索引。
func (s *FileService) DetectLatestIndexVersion(ctx context.Context, bucket, accountID string, max int) (int, error) {
	if max <= 0 || max > 500 {
		max = 500
	}
	latest := 0
	for v := 1; v <= max; v++ {
		targetURL, err := download.BuildURL(bucket, fmt.Sprintf("%s/index.%d.json", accountID, v))
		if err != nil {
			return latest, err
		}
		exists, err := s.Downloader.Exists(ctx, targetURL)
		if err != nil {
			if latest > 0 {
				return latest, nil
			}
			return 0, fmt.Errorf("探测 index.%d.json 失败: %w", v, err)
		}
		if !exists {
			break
		}
		latest = v
	}
	if latest == 0 {
		return 0, errors.New("未找到任何 index.N.json")
	}
	return latest, nil
}

// DownloadIndex 下载 index.N.json 并返回内容与本地路径。
func (s *FileService) DownloadIndex(ctx context.Context, bucket, accountID string, version int, progress download.Progress) ([]byte, string, error) {
	if version < 1 {
		return nil, "", errors.New("索引版本号必须大于 0")
	}
	saveDir := s.Store.Settings().DownloadDir
	rel := fmt.Sprintf("%s/index.%d.json", accountID, version)
	targetURL, err := download.BuildURL(bucket, rel)
	if err != nil {
		return nil, "", err
	}
	dest, err := fsutil.SafeJoin(saveDir, rel)
	if err != nil {
		return nil, "", err
	}
	dest = fsutil.UniquePath(filepath.Dir(dest), filepath.Base(dest))
	if err := s.Downloader.Download(ctx, targetURL, dest, progress); err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		return nil, dest, err
	}
	return data, dest, nil
}

// DownloadEntry 下载索引中的条目。隐私条目会用 passphrase 解密。
func (s *FileService) DownloadEntry(ctx context.Context, entry model.IndexEntry, saveDir, passphrase string, progress download.Progress) (string, error) {
	if saveDir == "" {
		saveDir = s.Store.Settings().DownloadDir
	}
	bucket := entry.Bucket
	if strings.TrimSpace(bucket) == "" {
		bucket = s.Store.Settings().Bucket
	}
	targetURL, err := download.BuildURL(bucket, entry.RemotePath)
	if err != nil {
		return "", err
	}
	if entry.Privacy {
		if strings.TrimSpace(passphrase) == "" {
			return "", ErrVaultLocked
		}
		tmpDir, err := os.MkdirTemp("", "knos-decrypt-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmpDir)
		encPath := filepath.Join(tmpDir, "download.bin")
		if err := s.Downloader.Download(ctx, targetURL, encPath, progress); err != nil {
			return "", err
		}
		enc, err := os.ReadFile(encPath)
		if err != nil {
			return "", err
		}
		plain, err := vault.Decrypt(passphrase, enc)
		if err != nil {
			return "", err
		}
		if entry.Compressed {
			zipPath := filepath.Join(tmpDir, "payload.zip")
			if err := os.WriteFile(zipPath, plain, 0o600); err != nil {
				return "", err
			}
			out, _, err := archive.ExtractSingleTo(zipPath, saveDir)
			if err != nil {
				return "", fmt.Errorf("解密成功但解压失败: %w", err)
			}
			return out, nil
		}
		if entry.SHA256 != "" {
			sum := sha256.Sum256(plain)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), entry.SHA256) {
				return "", errors.New("解密成功但 SHA-256 校验失败")
			}
		}
		name := entry.Name
		if name == "" {
			name = "decrypted_" + entry.ID
		}
		out := fsutil.UniquePath(saveDir, name)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(out, plain, 0o600); err != nil {
			return "", err
		}
		return out, nil
	}

	name := filepath.Base(entry.RemotePath)
	if name == "" || name == "." || name == "/" {
		name = entry.Name
	}
	if entry.Compressed && !archive.IsZip(name) {
		name = name + ".zip"
	}
	if name == "" {
		name = "download_" + entry.ID
	}
	out := fsutil.UniquePath(saveDir, name)
	if err := s.Downloader.Download(ctx, targetURL, out, progress); err != nil {
		return "", err
	}
	return out, nil
}

// ImportIndex 解析（必要时解密）索引内容。
func ImportIndex(data []byte, passphrase string) (*model.IndexFile, error) {
	raw := data
	if vault.IsEncrypted(raw) {
		if strings.TrimSpace(passphrase) == "" {
			return nil, ErrVaultLocked
		}
		var err error
		raw, err = vault.Decrypt(passphrase, raw)
		if err != nil {
			return nil, err
		}
	}
	var f model.IndexFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("索引 JSON 解析失败: %w", err)
	}
	if f.Format != model.IndexFormat {
		return nil, errors.New("不是 KN对象实例存储索引文件")
	}
	if f.Schema > model.IndexSchema {
		return nil, fmt.Errorf("索引版本过新（schema %d），请升级应用", f.Schema)
	}
	if f.AccountID == "" {
		return nil, errors.New("索引缺少账号信息")
	}
	if f.Entries == nil {
		f.Entries = []model.IndexEntry{}
	}
	return &f, nil
}

// MergeDownloadedIndex 合并下载到的索引并保存。
func (s *FileService) MergeDownloadedIndex(accountID string, idxStore *store.IndexStore, f *model.IndexFile) (int, error) {
	if f.AccountID != accountID {
		return 0, fmt.Errorf("索引属于账号 %s，与当前账号 %s 不一致", f.AccountID, accountID)
	}
	local, err := idxStore.Load(accountID)
	if err != nil {
		return 0, err
	}
	added, err := store.MergeIndex(local, *f)
	if err != nil {
		return 0, err
	}
	if err := idxStore.Save(local); err != nil {
		return 0, err
	}
	return added, nil
}

// EntryURL 返回条目的公开访问地址。
func EntryURL(entry model.IndexEntry, fallbackBucket string) string {
	bucket := entry.Bucket
	if strings.TrimSpace(bucket) == "" {
		bucket = fallbackBucket
	}
	return codemao.RemoteURL(bucket, entry.RemotePath)
}
