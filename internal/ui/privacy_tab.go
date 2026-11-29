package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/service"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type PrivacyTab struct {
	c    *Controller
	Root fyne.CanvasObject

	passEntry *widget.Entry
	passBtn   *widget.Button
	lockBtn   *widget.Button

	dirEntry   *widget.Entry
	chooseBtn  *widget.Button
	applyBtn   *widget.Button
	openBtn    *widget.Button
	filesBox   *fyne.Container
	fileGroup  *widget.CheckGroup
	fileMap    map[string]string
	selectAll  *widget.Button
	refreshBtn *widget.Button
	selInfo    *widget.Label

	desc      *widget.Entry
	uploadBtn *widget.Button

	status   *widget.Label
	progress *progressView
	log      *logView

	library     []model.IndexEntry
	libraryList *widget.List
	libTitle    *widget.Label

	updating  bool
	uploading bool
}

func newPrivacyTab(c *Controller) *PrivacyTab {
	t := &PrivacyTab{c: c, fileMap: map[string]string{}}
	t.passEntry = widget.NewPasswordEntry()
	t.passEntry.SetPlaceHolder("隐私密码")
	t.passBtn = widget.NewButton("解锁", t.unlock)
	t.passBtn.Importance = widget.HighImportance
	t.lockBtn = widget.NewButton("锁定", func() {
		c.LockVault()
		t.passEntry.SetText("")
		t.Refresh()
	})
	passRow := container.NewBorder(nil, nil, nil, container.NewHBox(t.passBtn, t.lockBtn), t.passEntry)
	passCard := widget.NewCard("隐私密码", "", container.NewVBox(passRow))

	t.dirEntry = widget.NewEntry()
	t.dirEntry.SetPlaceHolder("文件夹路径")
	t.chooseBtn = widget.NewButton("选择文件夹", t.chooseFolder)
	t.applyBtn = widget.NewButton("应用", t.applyFolder)
	t.openBtn = widget.NewButton("打开", func() {
		dir := strings.TrimSpace(t.dirEntry.Text)
		if dir == "" {
			dir = c.Store.Settings().PrivacyDir
		}
		if err := openPath(dir); err != nil {
			dialog.ShowError(err, c.Window)
		}
	})
	t.filesBox = container.NewVBox()
	t.selInfo = widget.NewLabel("未选择文件")
	t.selectAll = widget.NewButton("全选", func() {
		if t.fileGroup != nil {
			labels := make([]string, 0, len(t.fileMap))
			for label := range t.fileMap {
				labels = append(labels, label)
			}
			t.fileGroup.SetSelected(labels)
		}
	})
	t.refreshBtn = widget.NewButton("刷新", t.refreshFiles)
	fileScroll := container.NewVScroll(t.filesBox)
	fileScroll.SetMinSize(fyne.NewSize(0, 170))
	folderCard := widget.NewCard("隐私文件夹", "", container.NewVBox(
		container.NewBorder(nil, nil, nil, container.NewHBox(t.chooseBtn, t.applyBtn, t.openBtn), t.dirEntry),
		container.NewHBox(t.refreshBtn, t.selectAll, t.selInfo),
		fileScroll,
	))

	t.desc = widget.NewEntry()
	t.desc.SetPlaceHolder("可选")
	t.uploadBtn = widget.NewButton("加密上传", t.startUpload)
	t.uploadBtn.Importance = widget.HighImportance
	t.progress = newProgressView()
	t.status = widget.NewLabel("")
	t.status.Wrapping = fyne.TextWrapWord
	t.log = newLogView()

	topContent := container.NewVBox(
		passCard,
		folderCard,
		t.log.Root(),
		widget.NewSeparator(),
	)
	topScroll := container.NewVScroll(container.NewPadded(topContent))
	topScroll.SetMinSize(fyne.NewSize(0, 340))

	t.libTitle = widget.NewLabelWithStyle("隐私文件库", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	t.libraryList = widget.NewList(
		func() int { return len(t.library) },
		func() fyne.CanvasObject { return newIndexRow(c, false) },
		func(i widget.ListItemID, o fyne.CanvasObject) {
			if row, ok := o.(*indexRow); ok && i >= 0 && i < len(t.library) {
				row.update(t.library[i])
			}
		},
	)
	libraryBox := container.NewBorder(
		container.NewVBox(t.libTitle),
		nil, nil, nil, t.libraryList,
	)
	split := container.NewVSplit(topScroll, libraryBox)
	split.SetOffset(0.62)
	bottom := container.NewVBox(
		fieldRow("描述", t.desc),
		container.NewHBox(t.uploadBtn),
		t.progress.Root(),
		t.status,
	)
	t.Root = container.NewBorder(nil, bottom, nil, nil, split)
	return t
}

func wrappedLabel(s string) *widget.Label {
	l := widget.NewLabel(s)
	l.Wrapping = fyne.TextWrapWord
	return l
}

func (t *PrivacyTab) Refresh() {
	t.updating = true
	defer func() { t.updating = false }()
	settings := t.c.Store.Settings()
	if t.c.VaultUnlocked() {
		t.passBtn.SetText("已解锁")
		t.passBtn.Disable()
		t.lockBtn.Enable()
		t.passEntry.Disable()
	} else {
		t.passEntry.Enable()
		t.lockBtn.Disable()
		if settings.VaultCheck == "" {
			t.passBtn.SetText("设置密码")
		} else {
			t.passBtn.SetText("解锁")
		}
		t.passBtn.Enable()
	}
	if t.dirEntry.Text != settings.PrivacyDir {
		t.dirEntry.SetText(settings.PrivacyDir)
	}
	if !settings.IndexEnabled {
		t.desc.Disable()
		t.desc.SetPlaceHolder("需要启用索引")
	} else {
		t.desc.Enable()
		t.desc.SetPlaceHolder("可选")
	}
	t.refreshFiles()
	t.refreshLibrary()
}

func (t *PrivacyTab) refreshFiles() {
	dir := strings.TrimSpace(t.dirEntry.Text)
	if dir == "" {
		dir = t.c.Store.Settings().PrivacyDir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			if mkErr := os.MkdirAll(dir, 0o755); mkErr == nil {
				entries, err = os.ReadDir(dir)
			}
		}
	}
	if err != nil {
		t.filesBox.RemoveAll()
		t.filesBox.Add(wrappedLabel("无法读取文件夹：" + err.Error()))
		t.fileGroup = nil
		t.fileMap = map[string]string{}
		t.selInfo.SetText("未选择文件")
		return
	}
	var labels []string
	t.fileMap = map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		label := fmt.Sprintf("%s  ·  %s", e.Name(), humanSize(info.Size()))
		labels = append(labels, label)
		t.fileMap[label] = filepath.Join(dir, e.Name())
	}
	sort.Strings(labels)
	t.filesBox.RemoveAll()
	if len(labels) == 0 {
		t.filesBox.Add(wrappedLabel("文件夹为空"))
		t.fileGroup = nil
		t.selInfo.SetText("未选择文件")
		return
	}
	t.fileGroup = widget.NewCheckGroup(labels, func(selected []string) {
		t.selInfo.SetText(fmt.Sprintf("已选择 %d 个文件", len(selected)))
	})
	t.fileGroup.SetSelected(labels)
	t.filesBox.Add(t.fileGroup)
	t.selInfo.SetText(fmt.Sprintf("已选择 %d 个文件", len(labels)))
}

func (t *PrivacyTab) refreshLibrary() {
	account := t.c.ActiveAccount()
	if account == nil {
		t.library = nil
		t.libraryList.Refresh()
		t.libTitle.SetText("隐私文件库（未登录）")
		return
	}
	idx, err := t.c.Indexes.Load(account.UserID)
	if err != nil {
		t.library = nil
		t.libraryList.Refresh()
		t.libTitle.SetText("隐私文件库（读取索引失败）")
		return
	}
	var entries []model.IndexEntry
	for _, e := range idx.Entries {
		if e.Privacy {
			entries = append(entries, e)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].UploadedAt.After(entries[j].UploadedAt) })
	t.library = entries
	t.libraryList.Refresh()
	t.libTitle.SetText(fmt.Sprintf("隐私文件库（%d 个条目）", len(entries)))
}

func (t *PrivacyTab) unlock() {
	pass := t.passEntry.Text
	settings := t.c.Store.Settings()
	if settings.VaultCheck == "" {
		// 首次设置时要求确认，避免输错密码后无法恢复。
		if strings.TrimSpace(pass) == "" {
			dialog.ShowError(errors.New("密码不能为空"), t.c.Window)
			return
		}
		t.c.promptPassword("确认隐私密码", "再次输入密码。", func(confirm string) {
			if confirm != pass {
				dialog.ShowError(errors.New("两次输入的密码不一致"), t.c.Window)
				return
			}
			first, err := t.c.UnlockVault(pass)
			if err != nil {
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.passEntry.SetText("")
			if first {
				dialog.ShowInformation("密码已设置", "忘记后无法解密。", t.c.Window)
			}
			t.Refresh()
		})
		return
	}
	first, err := t.c.UnlockVault(pass)
	if err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	t.passEntry.SetText("")
	if first {
		dialog.ShowInformation("密码已设置", "忘记后无法解密。", t.c.Window)
	}
	t.Refresh()
}

func (t *PrivacyTab) chooseFolder() {
	d := dialog.NewFolderOpen(func(uri fyne.ListableURI, err error) {
		if err != nil {
			dialog.ShowError(err, t.c.Window)
			return
		}
		if uri == nil {
			return
		}
		t.dirEntry.SetText(uriToPath(uri))
		t.applyFolder()
	}, t.c.Window)
	d.Show()
}

func (t *PrivacyTab) applyFolder() {
	dir := strings.TrimSpace(t.dirEntry.Text)
	if dir == "" {
		dialog.ShowError(errors.New("请选择隐私文件夹"), t.c.Window)
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	if err := t.c.Store.UpdateSettings(func(s *model.Settings) { s.PrivacyDir = dir }); err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	t.c.notify()
	t.c.settingsTab.Refresh()
	t.status.SetText("已保存。")
}

func (t *PrivacyTab) startUpload() {
	if t.uploading {
		return
	}
	account := t.c.ActiveAccount()
	if account == nil {
		dialog.ShowError(errors.New("请先登录账号"), t.c.Window)
		return
	}
	if !t.c.VaultUnlocked() {
		dialog.ShowError(errors.New("请先设置或解锁隐私密码"), t.c.Window)
		return
	}
	if t.fileGroup == nil {
		dialog.ShowError(errors.New("没有可上传的文件"), t.c.Window)
		return
	}
	selected := t.fileGroup.Selected
	if len(selected) == 0 {
		dialog.ShowError(errors.New("请至少选择一个文件"), t.c.Window)
		return
	}
	var paths []string
	for _, label := range selected {
		if p := t.fileMap[label]; p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		dialog.ShowError(errors.New("选择已失效，请刷新列表"), t.c.Window)
		return
	}
	settings := t.c.Store.Settings()
	desc := strings.TrimSpace(t.desc.Text)
	if !settings.IndexEnabled {
		desc = ""
	}
	pass := t.c.VaultPass()
	t.uploading = true
	t.uploadBtn.Disable()
	t.progress.Start()
	t.status.SetText(fmt.Sprintf("准备加密上传 %d 个文件 ...", len(paths)))

	go func() {
		success, failed := 0, 0
		for i, path := range paths {
			name := filepath.Base(path)
			fyne.Do(func() { t.status.SetText(fmt.Sprintf("[%d/%d] 正在处理 %s ...", i+1, len(paths), name)) })
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
			res, err := t.c.Uploader.Upload(ctx, service.UploadOptions{
				Account:      *account,
				FilePath:     path,
				Description:  desc,
				Privacy:      true,
				Passphrase:   pass,
				IndexEnabled: settings.IndexEnabled,
				AutoZip:      settings.AutoZip,
				Progress: func(msg string) {
					fyne.Do(func() { t.status.SetText(fmt.Sprintf("[%d/%d] %s", i+1, len(paths), msg)) })
				},
			})
			cancel()
			if err != nil {
				failed++
				fyne.Do(func() {
					t.status.SetText(fmt.Sprintf("%s 上传失败：%v", name, err))
					t.log.Append("失败：" + name + " — " + err.Error())
				})
				continue
			}
			success++
			notes := []string{}
			if res.Compressed {
				notes = append(notes, "已压缩")
			}
			if res.Reused {
				notes = append(notes, "已复用")
			}
			if res.IndexVersion > 0 {
				notes = append(notes, fmt.Sprintf("index.%d.json", res.IndexVersion))
			}
			if res.IndexWarning != "" {
				notes = append(notes, res.IndexWarning)
			}
			note := ""
			if len(notes) > 0 {
				note = "（" + strings.Join(notes, "；") + "）"
			}
			fyne.Do(func() {
				t.log.Append("成功：" + name + note)
			})
		}
		fyne.Do(func() {
			t.uploading = false
			t.uploadBtn.Enable()
			t.progress.Done()
			t.status.SetText(fmt.Sprintf("隐私上传完成：成功 %d，失败 %d。", success, failed))
			t.c.notify()
		})
	}()
}
