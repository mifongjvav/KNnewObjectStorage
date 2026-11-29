package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/service"
	"KNnewObjectStorage/internal/vault"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"
)

type IndexTab struct {
	c    *Controller
	Root fyne.CanvasObject

	indexCheck  *widget.Check
	summary     *widget.Label
	syncBtn     *widget.Button
	downloadBtn *widget.Button
	importBtn   *widget.Button
	status      *widget.Label
	progress    *progressView

	entries  []model.IndexEntry
	list     *widget.List
	updating bool
}

func newIndexTab(c *Controller) *IndexTab {
	t := &IndexTab{c: c}
	t.indexCheck = widget.NewCheck("启用索引", func(checked bool) {
		if t.updating {
			return
		}
		if err := c.Store.UpdateSettings(func(s *model.Settings) { s.IndexEnabled = checked }); err != nil {
			dialog.ShowError(err, c.Window)
			return
		}
		c.notify()
		c.settingsTab.Refresh()
	})
	t.summary = widget.NewLabel("")
	t.summary.Wrapping = fyne.TextWrapWord
	t.syncBtn = widget.NewButton("同步到云端", t.syncIndex)
	t.syncBtn.Importance = widget.HighImportance
	t.downloadBtn = widget.NewButton("从云端下载", t.downloadIndexDialog)
	t.importBtn = widget.NewButton("导入索引文件", t.importFile)
	t.status = widget.NewLabel("")
	t.status.Wrapping = fyne.TextWrapWord
	t.progress = newProgressView()

	top := container.NewVBox(
		t.indexCheck,
		t.summary,
		container.NewHBox(t.syncBtn, t.downloadBtn, t.importBtn),
		widget.NewSeparator(),
	)
	bottom := container.NewVBox(t.progress.Root(), t.status)
	t.list = widget.NewList(
		func() int { return len(t.entries) },
		func() fyne.CanvasObject { return newIndexRow(c, true) },
		func(i widget.ListItemID, o fyne.CanvasObject) {
			if row, ok := o.(*indexRow); ok && i >= 0 && i < len(t.entries) {
				row.update(t.entries[i])
			}
		},
	)
	t.Root = container.NewBorder(top, bottom, nil, nil, t.list)
	return t
}

func (t *IndexTab) Refresh() {
	t.updating = true
	defer func() { t.updating = false }()
	settings := t.c.Store.Settings()
	t.indexCheck.SetChecked(settings.IndexEnabled)
	account := t.c.ActiveAccount()
	if account == nil {
		t.summary.SetText("未登录")
		t.entries = nil
		t.list.Refresh()
		t.syncBtn.Disable()
		t.downloadBtn.Disable()
		t.importBtn.Disable()
		return
	}
	t.syncBtn.Enable()
	t.downloadBtn.Enable()
	t.importBtn.Enable()
	idx, err := t.c.Indexes.Load(account.UserID)
	if err != nil {
		t.summary.SetText("读取本地索引失败：" + err.Error())
		t.entries = nil
		t.list.Refresh()
		return
	}
	remote := "未同步"
	if idx.RemoteVersion > 0 {
		remote = fmt.Sprintf("已同步 index.%d.json", idx.RemoteVersion)
	}
	t.summary.SetText(fmt.Sprintf("%s  ·  下一次 index.%d.json  ·  %d 条", remote, idx.NextVersion, len(idx.Entries)))
	entries := append([]model.IndexEntry(nil), idx.Entries...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].UploadedAt.After(entries[j].UploadedAt) })
	t.entries = entries
	t.list.Refresh()
}

func (t *IndexTab) syncIndex() {
	account := t.c.ActiveAccount()
	if account == nil {
		dialog.ShowError(errors.New("请先登录账号"), t.c.Window)
		return
	}
	idx, err := t.c.Indexes.Load(account.UserID)
	if err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	if idx.HasPrivacy() && !t.c.VaultUnlocked() {
		t.c.promptPassword("隐私密码", "", func(p string) {
			if _, err := t.c.UnlockVault(p); err != nil {
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.syncIndex()
		})
		return
	}
	pass := t.c.VaultPass()
	t.syncBtn.Disable()
	t.progress.Start()
	t.status.SetText("同步中...")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		version, err := t.c.Uploader.SyncIndex(ctx, *account, pass, func(msg string) {
			fyne.Do(func() { t.status.SetText(msg) })
		})
		fyne.Do(func() {
			t.syncBtn.Enable()
			if err != nil {
				t.progress.Stop()
				t.progress.Reset()
				t.status.SetText("索引同步失败：" + err.Error())
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.progress.Done()
			t.status.SetText(fmt.Sprintf("索引已同步为 index.%d.json", version))
			t.c.notify()
		})
	}()
}

func (t *IndexTab) downloadIndexDialog() {
	account := t.c.ActiveAccount()
	if account == nil {
		dialog.ShowError(errors.New("请先登录账号"), t.c.Window)
		return
	}
	defaultVersion := 1
	if idx, err := t.c.Indexes.Load(account.UserID); err == nil {
		if idx.RemoteVersion > 0 {
			defaultVersion = idx.RemoteVersion
		} else if idx.NextVersion > 1 {
			defaultVersion = idx.NextVersion - 1
		}
	}
	versionEntry := widget.NewEntry()
	versionEntry.SetText(strconv.Itoa(defaultVersion))
	detectStatus := widget.NewLabel("")
	detectBtn := widget.NewButton("探测最新版本", nil)
	detectBtn.Importance = widget.LowImportance
	detectBtn.OnTapped = func() {
		detectBtn.Disable()
		detectStatus.SetText("探测中...")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			version, err := t.c.Files.DetectLatestIndexVersion(ctx, t.c.Store.Settings().Bucket, account.UserID, 500)
			fyne.Do(func() {
				detectBtn.Enable()
				if err != nil {
					detectStatus.SetText("探测失败：" + err.Error())
					return
				}
				versionEntry.SetText(strconv.Itoa(version))
				detectStatus.SetText(fmt.Sprintf("index.%d.json", version))
			})
		}()
	}
	versionRow := container.NewBorder(nil, nil, nil, detectBtn, versionEntry)
	content := container.NewVBox(
		fieldRow("版本", versionRow),
		detectStatus,
	)
	d := dialog.NewCustomConfirm("从云端下载索引", "下载", "取消", content, func(ok bool) {
		if !ok {
			return
		}
		version, err := strconv.Atoi(strings.TrimSpace(versionEntry.Text))
		if err != nil || version < 1 {
			dialog.ShowError(errors.New("版本号必须是大于 0 的整数"), t.c.Window)
			return
		}
		t.downloadIndex(*account, version)
	}, t.c.Window)
	d.Show()
	d.Resize(fyne.NewSize(560, 340))
}

func (t *IndexTab) downloadIndex(account model.Account, version int) {
	t.downloadBtn.Disable()
	t.progress.Start()
	t.status.SetText(fmt.Sprintf("正在下载 index.%d.json ...", version))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		data, path, err := t.c.Files.DownloadIndex(ctx, t.c.Store.Settings().Bucket, account.UserID, version, nil)
		fyne.Do(func() {
			t.downloadBtn.Enable()
			t.progress.Stop()
			t.progress.Reset()
			if err != nil {
				t.status.SetText("索引下载失败：" + err.Error())
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.status.SetText(fmt.Sprintf("已下载 index.%d.json 到 %s", version, path))
			t.handleIndexData(data, path, "云端索引")
		})
	}()
}

func (t *IndexTab) importFile() {
	fd := dialog.NewFileOpen(func(reader fyne.URIReadCloser, err error) {
		if err != nil {
			dialog.ShowError(err, t.c.Window)
			return
		}
		if reader == nil {
			return
		}
		path := uriToPath(reader.URI())
		data, readErr := os.ReadFile(path)
		_ = reader.Close()
		if readErr != nil {
			dialog.ShowError(readErr, t.c.Window)
			return
		}
		t.handleIndexData(data, path, "本地索引文件")
	}, t.c.Window)
	fd.SetFilter(storage.NewExtensionFileFilter([]string{".json"}))
	fd.Show()
}

// handleIndexData 解析索引文件；如果是加密索引则提示密码。
func (t *IndexTab) handleIndexData(data []byte, localPath, source string) {
	account := t.c.ActiveAccount()
	if account == nil {
		dialog.ShowError(errors.New("请先登录账号"), t.c.Window)
		return
	}
	pass := t.c.VaultPass()
	f, err := service.ImportIndex(data, pass)
	if err == nil {
		t.mergeImported(f, localPath, source)
		return
	}
	if errors.Is(err, service.ErrVaultLocked) || errors.Is(err, vault.ErrWrongPassword) {
		t.c.promptPassword("加密索引", "", func(p string) {
			f2, err2 := service.ImportIndex(data, p)
			if err2 != nil {
				dialog.ShowError(err2, t.c.Window)
				return
			}
			t.mergeImported(f2, localPath, source)
			if _, uerr := t.c.UnlockVault(p); uerr == nil {
				t.c.notify()
			}
		})
		return
	}
	dialog.ShowError(err, t.c.Window)
}

func (t *IndexTab) mergeImported(f *model.IndexFile, localPath, source string) {
	account := t.c.ActiveAccount()
	if account == nil {
		return
	}
	added, err := t.c.Files.MergeDownloadedIndex(account.UserID, t.c.Indexes, f)
	if err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	t.status.SetText(fmt.Sprintf("%s：索引版本 %d，合并了 %d 条新记录。", source, f.Version, added))
	t.c.notify()
}
