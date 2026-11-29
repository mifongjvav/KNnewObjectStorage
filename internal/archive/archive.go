package archive

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"KNnewObjectStorage/internal/fsutil"
)

const (
	MetaName = "knos-meta.json"
	Format   = "knos-zip"
)

var ErrNotAutoZip = errors.New("不是本应用自动生成的 ZIP")

// Metadata 写在 ZIP 内的 knos-meta.json，用于下载后自动还原原始文件名。
type Metadata struct {
	Format       string    `json:"format"`
	OriginalName string    `json:"original_name"`
	SHA256       string    `json:"sha256"`
	Size         int64     `json:"size"`
	Description  string    `json:"description,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// CreateSingleZip 把一个文件压缩为临时 ZIP，并在其中写入元数据。
// 调用方负责删除返回的临时文件。
func CreateSingleZip(srcPath, description string) (zipPath string, meta Metadata, err error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", Metadata{}, fmt.Errorf("读取文件信息失败: %w", err)
	}
	if info.IsDir() {
		return "", Metadata{}, errors.New("不能压缩文件夹")
	}
	tmp, err := os.CreateTemp("", "knos-*.zip")
	if err != nil {
		return "", Metadata{}, fmt.Errorf("创建临时 ZIP 失败: %w", err)
	}
	zipPath = tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(zipPath)
	}

	zw := zip.NewWriter(tmp)
	in, err := os.Open(srcPath)
	if err != nil {
		cleanup()
		return "", Metadata{}, fmt.Errorf("打开源文件失败: %w", err)
	}
	defer in.Close()

	header := &zip.FileHeader{
		Name:   filepath.Base(srcPath),
		Method: zip.Deflate,
	}
	header.SetModTime(info.ModTime())
	w, err := zw.CreateHeader(header)
	if err != nil {
		cleanup()
		return "", Metadata{}, fmt.Errorf("创建 ZIP 条目失败: %w", err)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), in)
	if err != nil {
		cleanup()
		return "", Metadata{}, fmt.Errorf("写入 ZIP 失败: %w", err)
	}
	meta = Metadata{
		Format:       Format,
		OriginalName: filepath.Base(srcPath),
		SHA256:       hex.EncodeToString(h.Sum(nil)),
		Size:         n,
		Description:  description,
		CreatedAt:    time.Now(),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		cleanup()
		return "", Metadata{}, err
	}
	mw, err := zw.Create(MetaName)
	if err != nil {
		cleanup()
		return "", Metadata{}, err
	}
	if _, err := mw.Write(metaBytes); err != nil {
		cleanup()
		return "", Metadata{}, err
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return "", Metadata{}, fmt.Errorf("关闭 ZIP 失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(zipPath)
		return "", Metadata{}, err
	}
	return zipPath, meta, nil
}

// ReadMeta 读取自动压缩 ZIP 的元数据。
func ReadMeta(zipPath string) (*Metadata, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("打开 ZIP 失败: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != MetaName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 1<<20))
		rc.Close()
		if err != nil {
			return nil, err
		}
		var m Metadata
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, ErrNotAutoZip
		}
		if m.Format != Format || m.OriginalName == "" {
			return nil, ErrNotAutoZip
		}
		return &m, nil
	}
	return nil, ErrNotAutoZip
}

// ExtractSingleTo 还原自动压缩的 ZIP，返回还原后的路径。
func ExtractSingleTo(zipPath, destDir string) (string, *Metadata, error) {
	meta, err := ReadMeta(zipPath)
	if err != nil {
		return "", nil, err
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", nil, fmt.Errorf("打开 ZIP 失败: %w", err)
	}
	defer zr.Close()

	var target *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Name == MetaName {
			continue
		}
		if f.Name == meta.OriginalName || target == nil {
			target = f
		}
		if f.Name == meta.OriginalName {
			break
		}
	}
	if target == nil {
		return "", nil, errors.New("ZIP 中没有可还原的文件")
	}
	destDir = strings.TrimSpace(destDir)
	if destDir == "" {
		destDir = filepath.Dir(zipPath)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", nil, err
	}
	outPath := fsutil.UniquePath(destDir, meta.OriginalName)
	rc, err := target.Open()
	if err != nil {
		return "", nil, err
	}
	defer rc.Close()
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), rc)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(outPath)
		if copyErr != nil {
			return "", nil, copyErr
		}
		return "", nil, closeErr
	}
	if meta.SHA256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), meta.SHA256) {
		_ = os.Remove(outPath)
		return "", nil, errors.New("ZIP 内容校验失败（SHA-256 不匹配）")
	}
	return outPath, meta, nil
}

// ExtractAll 把 ZIP 解压到目录中（手动解压功能）。
func ExtractAll(zipPath, destDir string) ([]string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("打开 ZIP 失败: %w", err)
	}
	defer zr.Close()
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}
	var extracted []string
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		target, err := fsutil.SafeJoin(destDir, name)
		if err != nil {
			return extracted, fmt.Errorf("ZIP 内包含非法路径 %q: %w", f.Name, err)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return extracted, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return extracted, err
		}
		if fsutil.UniquePath(filepath.Dir(target), filepath.Base(target)) != target {
			// 目标已存在时，避免覆盖已有文件。
			target = fsutil.UniquePath(filepath.Dir(target), filepath.Base(target))
		}
		rc, err := f.Open()
		if err != nil {
			return extracted, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			rc.Close()
			return extracted, err
		}
		_, copyErr := io.Copy(out, rc)
		rc.Close()
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(target)
			if copyErr != nil {
				return extracted, copyErr
			}
			return extracted, closeErr
		}
		extracted = append(extracted, target)
	}
	return extracted, nil
}

func IsZip(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".zip")
}
