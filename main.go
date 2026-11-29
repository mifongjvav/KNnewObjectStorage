package main

import (
	"fmt"
	"os"
	"runtime"

	"KNnewObjectStorage/internal/ui"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

func main() {
	setupFonts()
	ctrl, err := ui.New()
	if err != nil {
		showStartupError(err)
		return
	}
	ctrl.Run()
}

// setupFonts 在 Windows 上使用系统中文字体，避免中文显示为方块。
func setupFonts() {
	if os.Getenv("FYNE_FONT") != "" {
		return
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = []string{
			`C:\Windows\Fonts\Deng.ttf`,
			`C:\Windows\Fonts\simhei.ttf`,
		}
	case "darwin":
		candidates = []string{
			"/System/Library/Fonts/Supplemental/Songti.ttc",
			"/System/Library/Fonts/PingFang.ttc",
		}
	default:
		candidates = []string{
			"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			_ = os.Setenv("FYNE_FONT", p)
			return
		}
	}
}

func showStartupError(err error) {
	fmt.Fprintln(os.Stderr, "启动失败:", err)
	a := app.New()
	w := a.NewWindow("KN对象实例存储 - 启动失败")
	label := widget.NewLabel("启动失败：\n" + err.Error())
	label.Wrapping = fyne.TextWrapWord
	w.SetContent(container.NewPadded(label))
	w.Resize(fyne.NewSize(560, 240))
	w.ShowAndRun()
}
