package ui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"KNnewObjectStorage/internal/download"
	"KNnewObjectStorage/internal/model"
	"KNnewObjectStorage/internal/service"
	"KNnewObjectStorage/internal/store"
	"KNnewObjectStorage/internal/systemdirs"
	"KNnewObjectStorage/internal/vault"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/widget"
)

// Controller 持有全局状态并协调各个标签页。
type Controller struct {
	App        fyne.App
	Window     fyne.Window
	Store      *store.Store
	Indexes    *store.IndexStore
	Uploader   *service.Uploader
	Files      *service.FileService
	Downloader *download.Client

	tabs *container.AppTabs

	accountSelect *widget.Select
	accountIDs    map[string]string
	updatingAcc   bool

	passMu sync.RWMutex
	pass   string

	startTab int

	downloadTab *DownloadTab
	uploadTab   *UploadTab
	privacyTab  *PrivacyTab
	indexTab    *IndexTab
	accountsTab *AccountsTab
	settingsTab *SettingsTab
}

// New 创建应用窗口。
func New() (*Controller, error) {
	configDir, err := appConfigDir()
	if err != nil {
		return nil, err
	}
	exeDir := executableDir()
	home, _ := os.UserHomeDir()
	if home == "" {
		home = exeDir
	}
	downloadsDir := systemdirs.Downloads()
	defaults := model.Settings{
		Bucket:       model.DefaultBucket,
		DownloadDir:  downloadsDir,
		PrivacyDir:   filepath.Join(home, "KNOS隐私空间"),
		IndexEnabled: true,
		AutoZip:      true,
		AutoUnzip:    true,
	}
	st, err := store.Open(configDir, defaults)
	if err != nil {
		return nil, err
	}
	idxStore, err := store.NewIndexStore(configDir)
	if err != nil {
		return nil, err
	}
	// 旧版本默认下载到可执行文件旁的 KNOSDownloads，启动时迁移到系统下载目录。
	initial := st.Settings()
	oldDefault := filepath.Join(exeDir, "KNOSDownloads")
	if downloadsDir != "" && downloadsDir != "." &&
		(strings.TrimSpace(initial.DownloadDir) == "" ||
			strings.EqualFold(filepath.Clean(initial.DownloadDir), filepath.Clean(oldDefault)) ||
			strings.EqualFold(filepath.Base(filepath.Clean(initial.DownloadDir)), "KNOSDownloads")) {
		if err := st.UpdateSettings(func(s *model.Settings) { s.DownloadDir = downloadsDir }); err != nil {
			return nil, err
		}
		initial = st.Settings()
	}
	// 首次运行时自动创建下载目录和隐私文件夹，避免界面显示“文件夹不存在”。
	for _, dir := range []string{initial.DownloadDir, initial.PrivacyDir} {
		if strings.TrimSpace(dir) != "" {
			_ = os.MkdirAll(dir, 0o755)
		}
	}

	a := app.New()
	w := a.NewWindow(windowTitle("下载"))
	c := &Controller{
		App:        a,
		Window:     w,
		Store:      st,
		Indexes:    idxStore,
		Uploader:   service.NewUploader(st, idxStore),
		Downloader: download.New(),
		accountIDs: map[string]string{},
	}
	c.Files = &service.FileService{Store: st, Downloader: c.Downloader}

	c.downloadTab = newDownloadTab(c)
	c.uploadTab = newUploadTab(c)
	c.privacyTab = newPrivacyTab(c)
	c.indexTab = newIndexTab(c)
	c.accountsTab = newAccountsTab(c)
	c.settingsTab = newSettingsTab(c)

	c.tabs = container.NewAppTabs(
		container.NewTabItem("下载", c.downloadTab.Root),
		container.NewTabItem("上传", c.uploadTab.Root),
		container.NewTabItem("隐私模式", c.privacyTab.Root),
		container.NewTabItem("索引", c.indexTab.Root),
		container.NewTabItem("账号", c.accountsTab.Root),
		container.NewTabItem("设置", c.settingsTab.Root),
	)
	c.tabs.SelectIndex(0)
	// 调试用：KNOS_START_TAB=0..5 可直接启动到指定标签页。
	if v := strings.TrimSpace(os.Getenv("KNOS_START_TAB")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < len(c.tabs.Items) {
			c.startTab = n
			c.tabs.SelectIndex(n)
		}
	}
	c.tabs.OnSelected = func(item *container.TabItem) {
		c.Window.SetTitle(windowTitle(item.Text))
	}
	c.setTitleForTab(c.startTab)

	c.accountSelect = widget.NewSelect(nil, func(string) {})
	accountBox := container.NewGridWrap(fyne.NewSize(280, c.accountSelect.MinSize().Height), c.accountSelect)
	topBar := container.NewHBox(
		layout.NewSpacer(),
		widget.NewLabel("当前账号:"),
		accountBox,
	)
	content := container.NewBorder(container.NewVBox(topBar, widget.NewSeparator()), nil, nil, nil, c.tabs)
	w.SetContent(content)
	w.Resize(fyne.NewSize(960, 680))
	w.CenterOnScreen()

	c.refreshAccountSelect()
	c.downloadTab.Refresh()
	c.uploadTab.Refresh()
	c.privacyTab.Refresh()
	c.indexTab.Refresh()
	c.accountsTab.Refresh()
	c.settingsTab.Refresh()
	return c, nil
}

func (c *Controller) Run() {
	c.Window.Show()
	c.tabs.SelectIndex(c.startTab)
	c.setTitleForTab(c.startTab)
	c.App.Run()
}

func windowTitle(page string) string {
	return model.AppName + " | " + page
}

func (c *Controller) setTitleForTab(index int) {
	page := "下载"
	if index >= 0 && index < len(c.tabs.Items) {
		page = c.tabs.Items[index].Text
	}
	c.Window.SetTitle(windowTitle(page))
}

func appConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("获取配置目录失败: %w", err)
	}
	dir := filepath.Join(base, "KNnewObjectStorage")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建配置目录失败: %w", err)
	}
	return dir, nil
}

func executableDir() string {
	p, err := os.Executable()
	if err != nil {
		if wd, err2 := os.Getwd(); err2 == nil {
			return wd
		}
		return "."
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	dir := filepath.Dir(p)
	// go run 时可执行文件在临时目录，改用当前目录更方便调试。
	tmp := strings.ToLower(os.TempDir())
	if strings.HasPrefix(strings.ToLower(dir), tmp) {
		if wd, err := os.Getwd(); err == nil {
			return wd
		}
	}
	return dir
}

func (c *Controller) ActiveAccount() *model.Account {
	return c.Store.ActiveAccount()
}

func (c *Controller) VaultPass() string {
	c.passMu.RLock()
	defer c.passMu.RUnlock()
	return c.pass
}

func (c *Controller) VaultUnlocked() bool {
	return c.VaultPass() != ""
}

func (c *Controller) LockVault() {
	c.passMu.Lock()
	c.pass = ""
	c.passMu.Unlock()
}

// UnlockVault 校验密码；首次使用时保存校验值。返回是否首次设置。
func (c *Controller) UnlockVault(pass string) (bool, error) {
	if strings.TrimSpace(pass) == "" {
		return false, errors.New("密码不能为空")
	}
	settings := c.Store.Settings()
	first := settings.VaultCheck == ""
	if first {
		check, err := vault.NewCheck(pass)
		if err != nil {
			return false, err
		}
		if err := c.Store.UpdateSettings(func(s *model.Settings) { s.VaultCheck = check }); err != nil {
			return false, fmt.Errorf("保存密码校验值失败: %w", err)
		}
	} else if !vault.VerifyCheck(pass, settings.VaultCheck) {
		return false, vault.ErrWrongPassword
	}
	c.passMu.Lock()
	c.pass = pass
	c.passMu.Unlock()
	return first, nil
}

// notify 刷新所有界面。必须在 Fyne 主线程调用；
// 后台任务请使用 fyne.Do(func(){ c.notify() }).
func (c *Controller) notify() {
	c.refreshAccountSelect()
	if c.downloadTab != nil {
		c.downloadTab.Refresh()
	}
	if c.uploadTab != nil {
		c.uploadTab.Refresh()
	}
	if c.privacyTab != nil {
		c.privacyTab.Refresh()
	}
	if c.indexTab != nil {
		c.indexTab.Refresh()
	}
	if c.accountsTab != nil {
		c.accountsTab.Refresh()
	}
}

func (c *Controller) refreshAccountSelect() {
	c.updatingAcc = true
	defer func() { c.updatingAcc = false }()
	accounts := c.Store.Accounts()
	labels := make([]string, 0, len(accounts))
	c.accountIDs = map[string]string{}
	activeLabel := ""
	activeID := c.Store.ActiveID()
	for _, a := range accounts {
		label := accountLabel(a)
		labels = append(labels, label)
		c.accountIDs[label] = a.UserID
		if a.UserID == activeID {
			activeLabel = label
		}
	}
	if len(accounts) == 0 {
		c.accountSelect.Options = []string{"未登录"}
		c.accountSelect.SetSelected("未登录")
		c.accountSelect.Disable()
		c.accountSelect.OnChanged = func(string) {}
		return
	}
	c.accountSelect.Enable()
	c.accountSelect.Options = labels
	c.accountSelect.OnChanged = func(label string) {
		if c.updatingAcc {
			return
		}
		id := c.accountIDs[label]
		if id == "" || id == c.Store.ActiveID() {
			return
		}
		if err := c.Store.SetActiveAccount(id); err != nil {
			dialog.ShowError(err, c.Window)
			return
		}
		c.notify()
	}
	if activeLabel == "" {
		activeLabel = labels[0]
	}
	c.accountSelect.SetSelected(activeLabel)
}

func accountLabel(a model.Account) string {
	name := strings.TrimSpace(a.Nickname)
	if name == "" {
		name = "账号"
	}
	return fmt.Sprintf("%s (%s)", name, a.UserID)
}

func (c *Controller) copyText(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	c.Window.Clipboard().SetContent(text)
}

func openPath(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("路径为空")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			cmd = exec.Command("explorer.exe", "/select,", path)
		} else {
			cmd = exec.Command("explorer.exe", path)
		}
	case "darwin":
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			cmd = exec.Command("open", "-R", path)
		} else {
			cmd = exec.Command("open", path)
		}
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开路径失败: %w", err)
	}
	return nil
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func shortTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

func truncateText(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

func uriToPath(u fyne.URI) string {
	if u == nil {
		return ""
	}
	if u.Scheme() != "file" {
		return u.Path()
	}
	p := u.Path()
	if runtime.GOOS == "windows" {
		p = strings.ReplaceAll(p, "/", `\`)
		if strings.HasPrefix(p, `\`) && len(p) >= 3 && p[2] == ':' {
			p = p[1:]
		}
		if a := u.Authority(); a != "" && !strings.HasPrefix(p, `\\`) {
			p = `\\` + a + p
		}
	}
	return filepath.Clean(p)
}
