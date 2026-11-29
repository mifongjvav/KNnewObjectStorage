package nativefile

import "errors"

var (
	// ErrCancelled 表示用户关闭了系统文件选择器。
	ErrCancelled = errors.New("file selection cancelled")
	// ErrUnsupported 表示当前平台没有原生文件选择器实现。
	ErrUnsupported = errors.New("native file picker unsupported")
)
