package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"KNnewObjectStorage/internal/model"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type SettingsTab struct {
	c    *Controller
	Root fyne.CanvasObject

	bucket     *widget.SelectEntry
	download   *widget.Entry
	privacy    *widget.Entry
	indexCheck *widget.Check
	autoZip    *widget.Check
	autoUnzip  *widget.Check
	status     *widget.Label
}

func newSettingsTab(c *Controller) *SettingsTab {
	t := &SettingsTab{c: c}
	t.bucket = widget.NewSelectEntry([]string{model.DefaultBucket})
	t.download = widget.NewEntry()
	t.privacy = widget.NewEntry()
	t.indexCheck = widget.NewCheck("启用索引", nil)
	t.autoZip = widget.NewCheck("自动 ZIP 压缩", nil)
	t.autoUnzip = widget.NewCheck("下载后自动解压", nil)
	t.status = widget.NewLabel("")
	t.status.Wrapping = fyne.TextWrapWord

	downloadRow := container.NewBorder(nil, nil, nil, widget.NewButton("选择", func() {
		t.chooseFolder(t.download)
	}), t.download)
	privacyRow := container.NewBorder(nil, nil, nil, widget.NewButton("选择", func() {
		t.chooseFolder(t.privacy)
	}), t.privacy)

	form := widget.NewForm(
		widget.NewFormItem("默认 Bucket", t.bucket),
		widget.NewFormItem("下载目录", downloadRow),
		widget.NewFormItem("隐私文件夹", privacyRow),
		widget.NewFormItem("", t.indexCheck),
		widget.NewFormItem("", t.autoZip),
		widget.NewFormItem("", t.autoUnzip),
	)
	saveBtn := widget.NewButton("保存设置", t.save)
	saveBtn.Importance = widget.HighImportance
	openConfigBtn := widget.NewButton("打开配置目录", func() {
		if err := openPath(c.Store.Dir()); err != nil {
			dialog.ShowError(err, c.Window)
		}
	})
	openDownloadBtn := widget.NewButton("打开下载目录", func() {
		dir := strings.TrimSpace(t.download.Text)
		_ = os.MkdirAll(dir, 0o755)
		if err := openPath(dir); err != nil {
			dialog.ShowError(err, c.Window)
		}
	})
	buttons := container.NewHBox(saveBtn, openConfigBtn, openDownloadBtn)

	top := container.NewVBox(
		form,
		buttons,
		t.status,
	)
	scroll := container.NewVScroll(top)
	t.Root = scroll
	return t
}

func (t *SettingsTab) Refresh() {
	settings := t.c.Store.Settings()
	t.bucket.SetOptions(uniqueStrings([]string{settings.Bucket, model.DefaultBucket}))
	t.bucket.SetText(settings.Bucket)
	t.download.SetText(settings.DownloadDir)
	t.privacy.SetText(settings.PrivacyDir)
	t.indexCheck.SetChecked(settings.IndexEnabled)
	t.autoZip.SetChecked(settings.AutoZip)
	t.autoUnzip.SetChecked(settings.AutoUnzip)
}

func (t *SettingsTab) chooseFolder(target *widget.Entry) {
	d := dialog.NewFolderOpen(func(uri fyne.ListableURI, err error) {
		if err != nil {
			dialog.ShowError(err, t.c.Window)
			return
		}
		if uri == nil {
			return
		}
		target.SetText(uriToPath(uri))
	}, t.c.Window)
	d.Show()
}

func (t *SettingsTab) save() {
	bucket := strings.TrimSpace(t.bucket.Text)
	if bucket == "" {
		dialog.ShowError(errors.New("Bucket 不能为空"), t.c.Window)
		return
	}
	downloadDir := strings.TrimSpace(t.download.Text)
	privacyDir := strings.TrimSpace(t.privacy.Text)
	if downloadDir == "" {
		dialog.ShowError(errors.New("下载目录不能为空"), t.c.Window)
		return
	}
	if privacyDir == "" {
		dialog.ShowError(errors.New("隐私文件夹不能为空"), t.c.Window)
		return
	}
	if err := os.MkdirAll(downloadDir, 0o755); err != nil {
		dialog.ShowError(fmt.Errorf("创建下载目录失败: %w", err), t.c.Window)
		return
	}
	if err := os.MkdirAll(privacyDir, 0o755); err != nil {
		dialog.ShowError(fmt.Errorf("创建隐私文件夹失败: %w", err), t.c.Window)
		return
	}
	if err := t.c.Store.UpdateSettings(func(s *model.Settings) {
		s.Bucket = bucket
		s.DownloadDir = filepath.Clean(downloadDir)
		s.PrivacyDir = filepath.Clean(privacyDir)
		s.IndexEnabled = t.indexCheck.Checked
		s.AutoZip = t.autoZip.Checked
		s.AutoUnzip = t.autoUnzip.Checked
	}); err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	t.status.SetText("设置已保存。")
	t.c.notify()
	t.Refresh()
}
