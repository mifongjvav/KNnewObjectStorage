//go:build !windows

package systemdirs

import (
	"os"
	"path/filepath"
)

// Downloads 返回当前用户的下载文件夹。
func Downloads() string {
	home, _ := os.UserHomeDir()
	if home == "" {
		return "."
	}
	return filepath.Join(home, "Downloads")
}
