//go:build windows

package nativefile

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ofnReadOnly        = 0x00000001
	ofnHIDEREADONLY    = 0x00000004
	ofnNoChangeDir     = 0x00000008
	ofnPathMustExist   = 0x00000800
	ofnFileMustExist   = 0x00001000
	ofnExplorer        = 0x00080000
	ofnDontAddToRecent = 0x02000000
)

var (
	comdlg32                 = windows.NewLazySystemDLL("comdlg32.dll")
	procGetOpenFileNameW     = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedError = comdlg32.NewProc("CommDlgExtendedError")
	user32                   = windows.NewLazySystemDLL("user32.dll")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
)

// openFileNameW 对应 Windows 的 OPENFILENAMEW 结构。
type openFileNameW struct {
	structSize      uint32
	owner           uintptr
	instance        uintptr
	filter          *uint16
	customFilter    *uint16
	maxCustomFilter uint32
	filterIndex     uint32
	file            *uint16
	maxFile         uint32
	fileTitle       *uint16
	maxFileTitle    uint32
	initialDir      *uint16
	title           *uint16
	flags           uint32
	fileOffset      uint16
	fileExtension   uint16
	defExt          *uint16
	custData        uintptr
	hook            uintptr
	templateName    *uint16
	reserved        uintptr
	reserved2       uint32
	flagsEx         uint32
}

// OpenFile 打开 Windows 系统文件选择器，返回用户选择的文件路径。
func OpenFile(title string) (string, error) {
	// 文件对话框的 Shell 视图需要 STA COM；锁定线程确保初始化/使用/释放在同一线程。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, uint32(windows.COINIT_APARTMENTTHREADED)); err == nil {
		defer windows.CoUninitialize()
	}

	filter := make([]uint16, 0, 64)
	for _, s := range []string{"所有文件 (*.*)", "*.*"} {
		u, err := windows.UTF16FromString(s)
		if err != nil {
			return "", err
		}
		filter = append(filter, u...)
	}
	filter = append(filter, 0)

	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, 32768)
	owner, _, _ := procGetForegroundWindow.Call()

	ofn := openFileNameW{
		structSize:  uint32(unsafe.Sizeof(openFileNameW{})),
		owner:       owner,
		filter:      &filter[0],
		filterIndex: 1,
		file:        &buf[0],
		maxFile:     uint32(len(buf)),
		title:       titlePtr,
		flags: ofnExplorer | ofnFileMustExist | ofnPathMustExist |
			ofnNoChangeDir | ofnHIDEREADONLY | ofnDontAddToRecent,
	}
	ret, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	if ret == 0 {
		code, _, _ := procCommDlgExtendedError.Call()
		if code == 0 {
			return "", ErrCancelled
		}
		return "", fmt.Errorf("系统文件选择器错误: 0x%X", code)
	}
	return windows.UTF16ToString(buf), nil
}
