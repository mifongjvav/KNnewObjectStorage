//go:build windows

package systemdirs

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Downloads 返回 Windows 系统“下载”文件夹；失败时回退到用户目录下的 Downloads。
func Downloads() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0); err == nil && p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return "."
	}
	return filepath.Join(home, "Downloads")
}
