package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/service"
	"KNnewObjectStorage/internal/vault"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type logView struct {
	root   *container.Scroll
	box    *fyne.Container
	maxLen int
}

func newLogView() *logView {
	box := container.NewVBox()
	scroll := container.NewVScroll(box)
	scroll.SetMinSize(fyne.NewSize(0, 150))
	return &logView{root: scroll, box: box, maxLen: 250}
}

func (l *logView) Root() fyne.CanvasObject { return l.root }

func (l *logView) Append(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	fyne.Do(func() {
		label := widget.NewLabel(msg)
		label.Wrapping = fyne.TextWrapWord
		l.box.Add(label)
		for len(l.box.Objects) > l.maxLen {
			l.box.Remove(l.box.Objects[0])
		}
		l.root.ScrollToBottom()
	})
}

func (l *logView) Clear() {
	fyne.Do(func() {
		l.box.RemoveAll()
	})
}

type progressView struct {
	root     *fyne.Container
	finite   *widget.ProgressBar
	infinite *widget.ProgressBarInfinite
}

func newProgressView() *progressView {
	finite := widget.NewProgressBar()
	finite.Hide()
	infinite := widget.NewProgressBarInfinite()
	infinite.Hide()
	return &progressView{
		root:     container.NewStack(finite, infinite),
		finite:   finite,
		infinite: infinite,
	}
}

func (p *progressView) Root() fyne.CanvasObject { return p.root }

func (p *progressView) Start() {
	p.finite.SetValue(0)
	p.finite.Hide()
	p.infinite.Show()
	p.infinite.Start()
}

func (p *progressView) Update(received, total int64) {
	if total > 0 {
		if p.infinite.Running() {
			p.infinite.Stop()
		}
		p.infinite.Hide()
		p.finite.Show()
		v := float64(received) / float64(total)
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		p.finite.SetValue(v)
	}
}

func (p *progressView) Done() {
	if p.infinite.Running() {
		p.infinite.Stop()
	}
	p.infinite.Hide()
	p.finite.Show()
	p.finite.SetValue(1)
}

func (p *progressView) Reset() {
	if p.infinite.Running() {
		p.infinite.Stop()
	}
	p.infinite.Hide()
	p.finite.Hide()
	p.finite.SetValue(0)
}

func (p *progressView) Stop() {
	if p.infinite.Running() {
		p.infinite.Stop()
	}
}

// indexRow 是索引/隐私库中的一行。
type indexRow struct {
	*fyne.Container
	c           *Controller
	current     model.IndexEntry
	has         bool
	name        *widget.Label
	desc        *widget.Label
	meta        *widget.Label
	downloadBtn *widget.Button
}

func newIndexRow(c *Controller, showEdit bool) *indexRow {
	r := &indexRow{c: c}
	r.name = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	r.name.Truncation = fyne.TextTruncateEllipsis
	r.desc = widget.NewLabel("")
	r.desc.Truncation = fyne.TextTruncateEllipsis
	r.meta = widget.NewLabel("")
	r.meta.Truncation = fyne.TextTruncateEllipsis

	copyBtn := widget.NewButton("复制地址", func() {
		if !r.has {
			return
		}
		c.copyText(service.EntryURL(r.current, c.Store.Settings().Bucket))
	})
	copyBtn.Importance = widget.LowImportance
	r.downloadBtn = widget.NewButton("下载", func() {
		if !r.has {
			return
		}
		c.downloadEntry(r.current, nil)
	})
	buttons := container.NewHBox(copyBtn, r.downloadBtn)
	if showEdit {
		editBtn := widget.NewButton("描述", func() {
			if !r.has {
				return
			}
			c.editDescription(r.current)
		})
		editBtn.Importance = widget.LowImportance
		buttons.Add(editBtn)
	}
	labels := container.NewVBox(r.name, r.desc, r.meta)
	r.Container = container.NewBorder(nil, nil, nil, buttons, labels)
	sep := widget.NewSeparator()
	r.Container = container.NewVBox(r.Container, sep)
	return r
}

func (r *indexRow) update(e model.IndexEntry) {
	r.current = e
	r.has = true
	badges := ""
	if e.Privacy {
		badges += "  [隐私]"
	}
	if e.Compressed {
		badges += "  [ZIP]"
	}
	r.name.SetText(e.Name + badges)
	if strings.TrimSpace(e.Description) == "" {
		r.desc.SetText("")
	} else {
		r.desc.SetText(e.Description)
	}
	r.meta.SetText(fmt.Sprintf("远端：%s  ·  %s  ·  %s", e.RemotePath, humanSize(e.Size), shortTime(e.UploadedAt)))
	if e.Privacy {
		r.downloadBtn.SetText("解密下载")
	} else {
		r.downloadBtn.SetText("下载")
	}
	r.Refresh()
}

// historyRow 是下载历史中的一行。
type historyRow struct {
	*fyne.Container
	c       *Controller
	current model.HistoryEntry
	has     bool
	title   *widget.Label
	meta    *widget.Label
}

func newHistoryRow(c *Controller) *historyRow {
	r := &historyRow{c: c}
	r.title = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{})
	r.title.Truncation = fyne.TextTruncateEllipsis
	r.meta = widget.NewLabel("")
	r.meta.Truncation = fyne.TextTruncateEllipsis
	fillBtn := widget.NewButton("填入", func() {
		if r.has {
			c.downloadTab.fill(r.current.Author, r.current.Filename, r.current.Bucket)
		}
	})
	fillBtn.Importance = widget.LowImportance
	openBtn := widget.NewButton("打开目录", func() {
		if !r.has {
			return
		}
		target := filepath.Dir(r.current.LocalPath)
		if r.current.LocalPath == "" {
			target = c.Store.Settings().DownloadDir
		}
		if err := openPath(target); err != nil {
			dialog.ShowError(err, c.Window)
		}
	})
	openBtn.Importance = widget.LowImportance
	buttons := container.NewHBox(fillBtn, openBtn)
	r.Container = container.NewBorder(nil, nil, nil, buttons, container.NewVBox(r.title, r.meta))
	r.Container = container.NewVBox(r.Container, widget.NewSeparator())
	return r
}

func (r *historyRow) update(h model.HistoryEntry) {
	r.current = h
	r.has = true
	r.title.SetText(h.Filename)
	r.meta.SetText(fmt.Sprintf("作者：%s  ·  %s", h.Author, shortTime(h.Time)))
	r.Refresh()
}

func (c *Controller) promptPassword(title, message string, onOK func(string)) {
	entry := widget.NewPasswordEntry()
	entry.SetPlaceHolder("隐私密码")
	contentItems := []fyne.CanvasObject{}
	if strings.TrimSpace(message) != "" {
		contentItems = append(contentItems, widget.NewLabel(message))
	}
	contentItems = append(contentItems, entry)
	content := container.NewVBox(contentItems...)
	d := dialog.NewCustomConfirm(title, "确定", "取消", content, func(ok bool) {
		if !ok {
			return
		}
		p := entry.Text
		if strings.TrimSpace(p) == "" {
			dialog.ShowError(errors.New("密码不能为空"), c.Window)
			return
		}
		onOK(p)
	}, c.Window)
	d.Show()
	d.Resize(fyne.NewSize(460, 240))
}

// downloadEntry 下载索引中的一个条目。隐私条目会自动要求密码并解密。
func (c *Controller) downloadEntry(entry model.IndexEntry, onDone func(string)) {
	if entry.Privacy {
		if pass := c.VaultPass(); pass != "" {
			c.startEntryDownload(entry, pass, true, onDone)
			return
		}
		c.promptPassword("隐私密码", "", func(p string) {
			if _, err := c.UnlockVault(p); err != nil {
				dialog.ShowError(err, c.Window)
				return
			}
			c.startEntryDownload(entry, p, true, onDone)
		})
		return
	}
	c.startEntryDownload(entry, "", false, onDone)
}

func (c *Controller) startEntryDownload(entry model.IndexEntry, pass string, allowRetry bool, onDone func(string)) {
	progressLabel := widget.NewLabel("正在下载 " + entry.Name + " ...")
	bar := widget.NewProgressBarInfinite()
	bar.Start()
	content := container.NewVBox(progressLabel, bar)
	d := dialog.NewCustomWithoutButtons("请稍候", content, c.Window)
	d.Show()
	d.Resize(fyne.NewSize(460, 150))

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		saveDir := c.Store.Settings().DownloadDir
		if entry.Privacy {
			saveDir = c.Store.Settings().PrivacyDir
		}
		out, err := c.Files.DownloadEntry(ctx, entry, saveDir, pass, nil)
		if err == nil && !entry.Privacy && c.Store.Settings().AutoUnzip {
			if extracted, ok, uerr := c.Files.AutoUnzip(out); uerr == nil && ok {
				out = extracted
			}
		}
		fyne.Do(func() {
			bar.Stop()
			d.Hide()
			if err != nil {
				if allowRetry && entry.Privacy && errors.Is(err, vault.ErrWrongPassword) {
					c.promptPassword("密码错误", "", func(p string) {
						c.startEntryDownload(entry, p, false, onDone)
					})
					return
				}
				dialog.ShowError(err, c.Window)
				return
			}
			c.recordEntryHistory(entry, out)
			c.notify()
			if onDone != nil {
				onDone(out)
			}
			msg := widget.NewLabel("已保存到：\n" + out)
			msg.Wrapping = fyne.TextWrapWord
			dialog.ShowCustomConfirm("下载完成", "打开文件夹", "关闭", msg, func(open bool) {
				if open {
					if err := openPath(filepath.Dir(out)); err != nil {
						dialog.ShowError(err, c.Window)
					}
				}
			}, c.Window)
		})
	}()
}

func (c *Controller) recordEntryHistory(entry model.IndexEntry, localPath string) {
	// 隐私文件通过“隐私文件库”下载/解密，不写入普通下载历史，
	// 否则“填入”后只能拿到密文且文件名是哈希，容易误导。
	if entry.Privacy {
		return
	}
	acc := c.ActiveAccount()
	if acc == nil {
		return
	}
	uid := acc.UserID
	rel := strings.TrimLeft(entry.RemotePath, "/")
	filename := ""
	marker := "/" + uid + "/"
	if i := strings.Index(rel, marker); i >= 0 {
		filename = rel[i+len(marker):]
	} else if strings.HasPrefix(rel, uid+"/") {
		filename = rel[len(uid)+1:]
	} else {
		filename = filepath.Base(rel)
	}
	if strings.TrimSpace(filename) == "" {
		return
	}
	bucket := c.Store.Settings().Bucket
	_ = c.Store.AddHistory(model.HistoryEntry{
		Author:    uid,
		Filename:  filename,
		Bucket:    bucket,
		LocalPath: localPath,
		Time:      time.Now(),
	})
}

func (c *Controller) editDescription(entry model.IndexEntry) {
	account := c.ActiveAccount()
	if account == nil {
		dialog.ShowError(errors.New("请先登录账号"), c.Window)
		return
	}
	desc := widget.NewEntry()
	desc.SetText(entry.Description)
	desc.MultiLine = true
	desc.SetMinRowsVisible(3)
	content := container.NewVBox(widget.NewLabel("描述"), desc)
	d := dialog.NewCustomConfirm("编辑描述", "保存", "取消", content, func(ok bool) {
		if !ok {
			return
		}
		idx, err := c.Indexes.Load(account.UserID)
		if err != nil {
			dialog.ShowError(err, c.Window)
			return
		}
		target := idx.FindByID(entry.ID)
		if target == nil {
			dialog.ShowError(errors.New("索引中找不到该条目"), c.Window)
			return
		}
		target.Description = desc.Text
		if err := c.Indexes.Save(idx); err != nil {
			dialog.ShowError(err, c.Window)
			return
		}
		c.notify()
		dialog.ShowInformation("已保存", "已保存到本地索引；同步索引后生效。", c.Window)
	}, c.Window)
	d.Show()
	d.Resize(fyne.NewSize(520, 300))
}
