package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"KNnewObjectStorage/internal/archive"
	"KNnewObjectStorage/internal/fsutil"
	"KNnewObjectStorage/internal/model"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"
)

type DownloadTab struct {
	c    *Controller
	Root fyne.CanvasObject

	bucket    *widget.SelectEntry
	author    *widget.SelectEntry
	filename  *widget.SelectEntry
	autoUnzip *widget.Check
	status    *widget.Label
	progress  *progressView
	dlBtn     *widget.Button

	history     []model.HistoryEntry
	historyList *widget.List
	updating    bool
}

func newDownloadTab(c *Controller) *DownloadTab {
	t := &DownloadTab{c: c}
	t.bucket = widget.NewSelectEntry([]string{model.DefaultBucket})
	t.author = widget.NewSelectEntry(nil)
	t.author.SetPlaceHolder("作者用户ID")
	t.filename = widget.NewSelectEntry(nil)
	t.filename.SetPlaceHolder("例如 main.zip")
	t.autoUnzip = widget.NewCheck("下载后自动解压", func(checked bool) {
		if t.updating {
			return
		}
		if err := c.Store.UpdateSettings(func(s *model.Settings) { s.AutoUnzip = checked }); err != nil {
			dialog.ShowError(err, c.Window)
			return
		}
		c.notify()
		c.settingsTab.Refresh()
	})
	t.status = widget.NewLabel("")
	t.status.Wrapping = fyne.TextWrapWord
	t.progress = newProgressView()

	t.dlBtn = widget.NewButton("下载", t.startDownload)
	t.dlBtn.Importance = widget.HighImportance
	unzipBtn := widget.NewButton("手动解压 ZIP", t.manualUnzip)
	openBtn := widget.NewButton("打开下载目录", func() {
		dir := c.Store.Settings().DownloadDir
		_ = os.MkdirAll(dir, 0o755)
		if err := openPath(dir); err != nil {
			dialog.ShowError(err, c.Window)
		}
	})
	buttons := container.NewHBox(t.dlBtn, unzipBtn, openBtn)

	form := container.NewVBox(
		fieldRow("Bucket", t.bucket),
		fieldRow("作者", t.author),
		fieldRow("文件名", t.filename),
		t.autoUnzip,
		container.NewHBox(buttons),
		t.progress.Root(),
		t.status,
	)

	t.historyList = widget.NewList(
		func() int { return len(t.history) },
		func() fyne.CanvasObject { return newHistoryRow(c) },
		func(i widget.ListItemID, o fyne.CanvasObject) {
			if row, ok := o.(*historyRow); ok && i >= 0 && i < len(t.history) {
				row.update(t.history[i])
			}
		},
	)
	historyTitle := widget.NewLabelWithStyle("最近下载", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	top := container.NewVBox(
		form,
		historyTitle,
	)
	t.Root = container.NewBorder(container.NewVBox(top, widget.NewSeparator()), nil, nil, nil, t.historyList)

	t.author.OnChanged = func(string) {
		if t.updating {
			return
		}
		t.filename.SetOptions(c.Store.FilenameOptions(strings.TrimSpace(t.author.Text)))
	}
	t.filename.OnChanged = func(s string) {
		if t.updating {
			return
		}
		if strings.TrimSpace(t.author.Text) == "" {
			if author, _ := c.Store.AuthorForFile(s); author != "" {
				t.updating = true
				t.author.SetText(author)
				t.filename.SetOptions(c.Store.FilenameOptions(author))
				t.updating = false
				t.status.SetText(fmt.Sprintf("已回忆作者 %s", author))
			}
		}
	}
	return t
}

func fieldRow(label string, field fyne.CanvasObject) fyne.CanvasObject {
	l := widget.NewLabel(label)
	l.Alignment = fyne.TextAlignTrailing
	return container.NewBorder(nil, nil, container.NewGridWrap(fyne.NewSize(80, l.MinSize().Height), l), nil, field)
}

func (t *DownloadTab) Refresh() {
	t.updating = true
	defer func() { t.updating = false }()

	settings := t.c.Store.Settings()
	buckets := []string{settings.Bucket, model.DefaultBucket}
	for _, h := range t.c.Store.History() {
		if h.Bucket != "" {
			buckets = append(buckets, h.Bucket)
		}
	}
	buckets = uniqueStrings(buckets)
	t.bucket.SetOptions(buckets)
	if strings.TrimSpace(t.bucket.Text) == "" {
		t.bucket.SetText(settings.Bucket)
	}
	if strings.TrimSpace(t.author.Text) == "" {
		t.filename.SetOptions(t.c.Store.FilenameOptions(""))
	} else {
		t.filename.SetOptions(t.c.Store.FilenameOptions(strings.TrimSpace(t.author.Text)))
	}
	t.autoUnzip.SetChecked(settings.AutoUnzip)

	t.history = t.c.Store.History()
	t.historyList.Refresh()
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (t *DownloadTab) fill(author, filename, bucket string) {
	t.updating = true
	if bucket != "" {
		t.bucket.SetText(bucket)
	}
	t.author.SetText(author)
	t.filename.SetOptions(t.c.Store.FilenameOptions(author))
	t.filename.SetText(filename)
	t.updating = false
}

func (t *DownloadTab) startDownload() {
	author := strings.TrimSpace(t.author.Text)
	filename := strings.TrimSpace(t.filename.Text)
	if author == "" || filename == "" {
		dialog.ShowError(errors.New("请填写作者用户ID和文件名"), t.c.Window)
		return
	}
	bucket := strings.TrimSpace(t.bucket.Text)
	if bucket == "" {
		bucket = model.DefaultBucket
	}
	rel, err := fsutil.SanitizeRelPath(author + "/" + filename)
	if err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	saveDir := t.c.Store.Settings().DownloadDir
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		dialog.ShowError(err, t.c.Window)
		return
	}
	autoUnzip := t.c.Store.Settings().AutoUnzip

	t.dlBtn.Disable()
	t.progress.Start()
	t.status.SetText("正在下载 " + rel + " ...")

	var last atomic.Int64
	progress := func(received, total int64) {
		now := time.Now().UnixMilli()
		if total > 0 && received < total && now-last.Load() < 120 {
			return
		}
		last.Store(now)
		fyne.Do(func() {
			t.progress.Update(received, total)
			if total > 0 {
				t.status.SetText(fmt.Sprintf("下载中：%s / %s（%.1f%%）", humanSize(received), humanSize(total), float64(received)*100/float64(total)))
			} else {
				t.status.SetText("下载中：已接收 " + humanSize(received))
			}
		})
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		dest, err := t.c.Files.DownloadRel(ctx, bucket, rel, saveDir, progress)
		extracted := false
		if err == nil && autoUnzip {
			if newPath, ok, uerr := t.c.Files.AutoUnzip(dest); uerr == nil && ok {
				dest = newPath
				extracted = true
			}
		}
		if err == nil {
			_ = t.c.Store.AddHistory(model.HistoryEntry{
				Author:    author,
				Filename:  filename,
				Bucket:    bucket,
				LocalPath: dest,
				Time:      time.Now(),
			})
		}
		fyne.Do(func() {
			t.dlBtn.Enable()
			if err != nil {
				t.progress.Stop()
				t.progress.Reset()
				t.status.SetText("下载失败：" + err.Error())
				dialog.ShowError(err, t.c.Window)
				return
			}
			t.progress.Done()
			extra := ""
			if extracted {
				extra = "（已自动解压）"
			}
			t.status.SetText("下载完成" + extra + "：" + dest)
			t.c.notify()
			msg := widget.NewLabel("已保存到：\n" + dest)
			msg.Wrapping = fyne.TextWrapWord
			dialog.ShowCustomConfirm("下载完成", "打开文件夹", "关闭", msg, func(open bool) {
				if open {
					if err := openPath(filepath.Dir(dest)); err != nil {
						dialog.ShowError(err, t.c.Window)
					}
				}
			}, t.c.Window)
		})
	}()
}

func (t *DownloadTab) manualUnzip() {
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
		if path == "" {
			return
		}
		base := filepath.Base(path)
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if stem == "" {
			stem = "解压结果"
		}
		destDir := filepath.Join(filepath.Dir(path), stem+"_解压")
		for i := 1; ; i++ {
			if _, statErr := os.Stat(destDir); os.IsNotExist(statErr) {
				break
			}
			destDir = filepath.Join(filepath.Dir(path), fmt.Sprintf("%s_解压 (%d)", stem, i))
		}
		t.status.SetText("正在解压 " + base + " ...")
		go func() {
			files, uerr := archive.ExtractAll(path, destDir)
			fyne.Do(func() {
				if uerr != nil {
					t.status.SetText("解压失败：" + uerr.Error())
					dialog.ShowError(uerr, t.c.Window)
					return
				}
				t.status.SetText(fmt.Sprintf("解压完成，共 %d 个文件：%s", len(files), destDir))
			})
		}()
	}, t.c.Window)
	fd.SetFilter(storage.NewExtensionFileFilter([]string{".zip"}))
	fd.Show()
}
