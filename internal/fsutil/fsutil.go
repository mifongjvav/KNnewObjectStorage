package fsutil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// SanitizeRelPath 清理远端相对路径，拒绝绝对路径和 ..。
func SanitizeRelPath(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.TrimLeft(rel, "/")
	if rel == "" {
		return "", errors.New("路径不能为空")
	}
	parts := strings.Split(rel, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", errors.New("路径中不能包含 ..")
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return "", errors.New("路径不能为空")
	}
	return strings.Join(out, "/"), nil
}

// SafeJoin 把相对路径安全地拼接到 base 下，防止目录穿越。
func SafeJoin(base, rel string) (string, error) {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = strings.TrimLeft(rel, "/")
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == "." || cleaned == "" {
		return "", errors.New("文件名为空")
	}
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("非法路径: %s", rel)
	}
	full := filepath.Join(base, cleaned)
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	check, err := filepath.Rel(baseAbs, fullAbs)
	if err != nil {
		return "", err
	}
	if check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("非法路径: %s", rel)
	}
	return full, nil
}

// UniquePath 返回 dir 下不冲突的文件路径。name 会被限制为单个文件名。
func UniquePath(dir, name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "download"
	}
	path := filepath.Join(dir, name)
	if !exists(path) {
		return path
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem = name
		ext = ""
	}
	for i := 1; i < 10000; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if !exists(candidate) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, os.Getpid(), ext))
}

// UniquePathWithExt 与 UniquePath 类似，但可以强制指定扩展名。
func UniquePathWithExt(dir, name, ext string) string {
	name = strings.TrimSuffix(name, filepath.Ext(name)) + ext
	return UniquePath(dir, name)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// CopyFile 复制文件并返回字节数。
func CopyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return n, copyErr
	}
	if closeErr != nil {
		return n, closeErr
	}
	return n, nil
}
