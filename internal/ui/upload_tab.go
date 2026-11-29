package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/nativefile"
	"KNnewObjectStorage/internal/service"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type UploadTab struct {
	c    *Controller
	Root fyne.CanvasObject

	fileEntry *widget.Entry
	chooseBtn *widget.Button
	clearBtn  *widget.Button
	fileInfo  *widget.Label
	desc      *widget.Entry
	autoZip   *widget.Check
	indexInfo *widget.Label
	uploadBtn *widget.Button
	status    *widget.Label
	progress  *progressView
	urlLabel  *widget.Label
	urlCopy   *widget.Button
	urlValue  string

	filePath  string
	updating  bool
	uploading bool
}

func newUploadTab(c *Controller) *UploadTab {
	t := &UploadTab{c: c}
	t.fileEntry = widget.NewEntry()
	t.fileEntry.SetPlaceHolder("尚未选择文件")
	t.fileEntry.Disable()
	t.chooseBtn = widget.NewButton("选择文件", t.chooseFile)
	t.clearBtn = widget.NewButton("清除", func() {
		t.filePath = ""
		t.fileEntry.SetText("")
		t.fileInfo.SetText("")
		t.updateFileHint()
	})
	t.fileInfo = widget.NewLabel("")
	t.fileInfo.Wrapping = fyne.TextWrapWord
	t.desc = widget.NewEntry()
	t.desc.SetPlaceHolder("可选")
	t.autoZip = widget.NewCheck("自动 ZIP 压缩", func(checked bool) {
		if t.updating {
			return
		}
		if err := c.Store.UpdateSettings(func(s *model.Settings) { s.AutoZip = checked }); err != nil {
			dialog.ShowError(err, c.Window)
			return
		}
		c.notify()
		c.settingsTab.Refresh()
		t.updateFileHint()
	})
	t.indexInfo = widget.NewLabel("")
	t.indexInfo.Wrapping = fyne.TextWrapWord
	t.uploadBtn = widget.NewButton("上传", t.startUpload)
	t.uploadBtn.Importance = widget.HighImportance
	t.status = widget.NewLabel("")
	t.status.Wrapping = fyne.TextWrapWord
	t.progress = newProgressView()
	t.urlLabel = widget.NewLabel("")
	t.urlLabel.Wrapping = fyne.TextWrapWord
	t.urlCopy = widget.NewButton("复制地址", func() { c.copyText(t.urlValue) })
	t.urlCopy.Importance = widget.LowImportance
	t.urlCopy.Hide()
	t.urlLabel.Hide()

	fileRow := container.NewBorder(nil, nil, nil,
		container.NewHBox(t.chooseBtn, t.clearBtn),
		t.fileEntry,
	)
	urlRow := container.NewBorder(nil, nil, nil, t.urlCopy, t.urlLabel)
	top := container.NewVBox(
		fileRow,
		t.fileInfo,
		fieldRow("描述", t.desc),
		container.NewHBox(t.autoZip, t.indexInfo),
		container.NewHBox(t.uploadBtn),
		urlRow,
	)
	bottom := container.NewVBox(t.progress.Root(), t.status)
	t.Root = container.NewBorder(container.NewVBox(top, widget.NewSeparator()), bottom, nil, nil, nil)
	return t
}

func (t *UploadTab) Refresh() {
	t.updating = true
	defer func() { t.updating = false }()
	settings := t.c.Store.Settings()
	account := t.c.ActiveAccount()
	if account == nil {
		t.indexInfo.SetText("未登录")
	} else if settings.IndexEnabled {
		if idx, err := t.c.Indexes.Load(account.UserID); err == nil {
			t.indexInfo.SetText(fmt.Sprintf("索引 index.%d · %d 条", idx.NextVersion, len(idx.Entries)))
		} else {
			t.indexInfo.SetText("索引")
		}
	} else {
		t.indexInfo.SetText("索引关闭")
	}
	t.desc.Enable()
	if !settings.IndexEnabled {
		t.desc.Disable()
		t.desc.SetPlaceHolder("需要启用索引")
	} else {
		t.desc.SetPlaceHolder("可选")
	}
	t.autoZip.SetChecked(settings.AutoZip)
	t.updateFileHint()
}

func (t *UploadTab) chooseFile() {
	go func() {
		path, err := nativefile.OpenFile("选择文件")
		if errors.Is(err, nativefile.ErrUnsupported) {
			fyne.Do(t.chooseFileFyne)
			return
		}
		fyne.Do(func() {
			if errors.Is(err, nativefile.ErrCancelled) {
				return
			}
			if err != nil {
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.setFilePath(path)
		})
	}()
}

func (t *UploadTab) chooseFileFyne() {
	fd := dialog.NewFileOpen(func(reader fyne.URIReadCloser, err error) {
		if err != nil {
			dialog.ShowError(err, t.c.Window)
			return
		}
		if reader == nil {
			return
		}
		path := uriToPath(reader.URI())
		_ = reader.Close()
		t.setFilePath(path)
	}, t.c.Window)
	fd.Show()
}

func (t *UploadTab) setFilePath(path string) {
	if path == "" {
		return
	}
	t.filePath = path
	t.fileEntry.SetText(path)
	t.updateFileHint()
}

func (t *UploadTab) updateFileHint() {
	if t.filePath == "" {
		t.fileInfo.SetText("")
		return
	}
	info, err := os.Stat(t.filePath)
	if err != nil {
		t.fileInfo.SetText("无法读取文件：" + err.Error())
		return
	}
	name := filepath.Base(t.filePath)
	parts := []string{name, humanSize(info.Size())}
	if ext := filepath.Ext(name); ext != "" {
		parts = append(parts, strings.ToLower(ext))
	}
	hint := strings.Join(parts, "  ·  ")
	settings := t.c.Store.Settings()
	if service.IsForbiddenExt(name) {
		if settings.AutoZip {
			hint += "\n将自动压缩为 ZIP。"
		} else {
			hint += "\n需启用自动压缩。"
		}
	} else if info.Size() > model.ServerMaxUploadSize {
		if settings.AutoZip {
			hint += "\n超过 99,999,999 字节，将自动压缩。"
		} else {
			hint += "\n超过 99,999,999 字节，需启用自动压缩。"
		}
	}
	t.fileInfo.SetText(hint)
}

func (t *UploadTab) startUpload() {
	if t.uploading {
		return
	}
	account := t.c.ActiveAccount()
	if account == nil {
		dialog.ShowError(errors.New("请先登录账号"), t.c.Window)
		return
	}
	if strings.TrimSpace(t.filePath) == "" {
		dialog.ShowError(errors.New("请选择要上传的文件"), t.c.Window)
		return
	}
	if _, err := os.Stat(t.filePath); err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	settings := t.c.Store.Settings()
	desc := strings.TrimSpace(t.desc.Text)
	if !settings.IndexEnabled {
		desc = ""
	}
	t.uploading = true
	t.uploadBtn.Disable()
	t.chooseBtn.Disable()
	t.progress.Start()
	t.status.SetText("准备上传 ...")
	t.urlLabel.Hide()
	t.urlCopy.Hide()
	t.urlValue = ""

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
		defer cancel()
		res, err := t.c.Uploader.Upload(ctx, service.UploadOptions{
			Account:      *account,
			FilePath:     t.filePath,
			Description:  desc,
			Privacy:      false,
			Passphrase:   t.c.VaultPass(),
			IndexEnabled: settings.IndexEnabled,
			AutoZip:      settings.AutoZip,
			Progress: func(msg string) {
				fyne.Do(func() { t.status.SetText(msg) })
			},
		})
		fyne.Do(func() {
			t.uploading = false
			t.uploadBtn.Enable()
			t.chooseBtn.Enable()
			if err != nil {
				t.progress.Stop()
				t.progress.Reset()
				t.status.SetText("上传失败：" + err.Error())
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.progress.Done()
			t.urlValue = res.URL
			t.urlLabel.SetText(res.URL)
			t.urlLabel.Show()
			t.urlCopy.Show()
			var notes []string
			if res.Compressed {
				notes = append(notes, "已自动压缩为 ZIP")
			}
			if res.Reused {
				notes = append(notes, "远端已有相同内容，已复用")
			}
			if res.IndexVersion > 0 {
				notes = append(notes, fmt.Sprintf("索引已同步为 index.%d.json", res.IndexVersion))
			}
			if res.IndexWarning != "" {
				notes = append(notes, res.IndexWarning)
			}
			note := ""
			if len(notes) > 0 {
				note = "（" + strings.Join(notes, "；") + "）"
			}
			t.status.SetText("上传成功" + note + "：" + res.URL)
			t.c.notify()
			if res.IndexWarning != "" {
				dialog.ShowInformation("索引未同步", res.IndexWarning, t.c.Window)
			}
		})
	}()
}
