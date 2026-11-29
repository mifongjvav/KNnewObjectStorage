//go:build !windows

package nativefile

// OpenFile 在非 Windows 平台返回 ErrUnsupported，由界面回退到 Fyne 文件选择器。
func OpenFile(title string) (string, error) {
	return "", ErrUnsupported
}
