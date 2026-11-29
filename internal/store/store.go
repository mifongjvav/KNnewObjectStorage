package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"KNnewObjectStorage/internal/model"
)

const maxHistory = 400

// Store 负责保存设置、账号和下载历史。
type Store struct {
	mu       sync.RWMutex
	dir      string
	settings model.Settings
	accounts []model.Account
	activeID string
	history  []model.HistoryEntry
	Warnings []string
}

type historyFile struct {
	Entries []model.HistoryEntry `json:"entries"`
}

// Open 读取配置目录。defaults 用于补齐缺失的设置项。
func Open(dir string, defaults model.Settings) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建配置目录失败: %w", err)
	}
	s := &Store{dir: dir}

	// settings.json
	s.settings = defaults
	if err := readJSON(filepath.Join(dir, "settings.json"), &s.settings, s); err != nil {
		return nil, err
	}
	s.settings = normalizeSettings(s.settings, defaults)

	// accounts.json
	var accounts model.AccountsFile
	if err := readJSON(filepath.Join(dir, "accounts.json"), &accounts, s); err != nil {
		return nil, err
	}
	if accounts.Accounts == nil {
		accounts.Accounts = []model.Account{}
	}
	s.accounts = accounts.Accounts
	s.activeID = accounts.ActiveID
	if s.activeID == "" && len(s.accounts) > 0 {
		s.activeID = s.accounts[0].UserID
	}
	if len(s.accounts) > 0 {
		found := false
		for _, a := range s.accounts {
			if a.UserID == s.activeID {
				found = true
				break
			}
		}
		if !found {
			s.activeID = s.accounts[0].UserID
		}
	}

	// history.json
	var hist historyFile
	if err := readJSON(filepath.Join(dir, "history.json"), &hist, s); err != nil {
		return nil, err
	}
	if hist.Entries != nil {
		s.history = hist.Entries
	}
	return s, nil
}

func normalizeSettings(v, defaults model.Settings) model.Settings {
	if strings.TrimSpace(v.Bucket) == "" {
		v.Bucket = defaults.Bucket
	}
	if strings.TrimSpace(v.DownloadDir) == "" {
		v.DownloadDir = defaults.DownloadDir
	}
	if strings.TrimSpace(v.PrivacyDir) == "" {
		v.PrivacyDir = defaults.PrivacyDir
	}
	return v
}

func readJSON(path string, v any, s *Store) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", filepath.Base(path), err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		backup := path + ".corrupt-" + time.Now().Format("20060102-150405")
		if renameErr := os.Rename(path, backup); renameErr != nil {
			return fmt.Errorf("解析 %s 失败且无法备份: %w", filepath.Base(path), err)
		}
		s.Warnings = append(s.Warnings, fmt.Sprintf("%s 已损坏，已备份为 %s", filepath.Base(path), filepath.Base(backup)))
	}
	return nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows 上偶发被占用，删除后重试一次。
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			return err2
		}
	}
	return nil
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) Settings() model.Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

// UpdateSettings 修改并持久化设置。
func (s *Store) UpdateSettings(fn func(*model.Settings)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.settings)
	return writeJSON(filepath.Join(s.dir, "settings.json"), s.settings)
}

func (s *Store) Accounts() []model.Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Account, len(s.accounts))
	copy(out, s.accounts)
	return out
}

func (s *Store) ActiveAccount() *model.Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.accounts {
		if a.UserID == s.activeID {
			c := a
			return &c
		}
	}
	return nil
}

func (s *Store) ActiveID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeID
}

func (s *Store) SetActiveAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, a := range s.accounts {
		if a.UserID == id {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("账号 %s 不存在", id)
	}
	s.activeID = id
	return s.saveAccountsLocked()
}

// AddOrUpdateAccount 保存账号，并把它设为当前账号。
func (s *Store) AddOrUpdateAccount(a model.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if a.AddedAt.IsZero() {
		a.AddedAt = now
	}
	a.LastLoginAt = now
	for i := range s.accounts {
		if s.accounts[i].UserID == a.UserID {
			if a.AddedAt.IsZero() {
				a.AddedAt = s.accounts[i].AddedAt
			}
			s.accounts[i] = a
			s.activeID = a.UserID
			return s.saveAccountsLocked()
		}
	}
	s.accounts = append(s.accounts, a)
	s.activeID = a.UserID
	return s.saveAccountsLocked()
}

func (s *Store) RemoveAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, a := range s.accounts {
		if a.UserID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("账号 %s 不存在", id)
	}
	s.accounts = append(s.accounts[:idx], s.accounts[idx+1:]...)
	if s.activeID == id {
		s.activeID = ""
		if len(s.accounts) > 0 {
			s.activeID = s.accounts[0].UserID
		}
	}
	return s.saveAccountsLocked()
}

func (s *Store) saveAccountsLocked() error {
	return writeJSON(filepath.Join(s.dir, "accounts.json"), model.AccountsFile{
		ActiveID: s.activeID,
		Accounts: s.accounts,
	})
}

func (s *Store) History() []model.HistoryEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.HistoryEntry, len(s.history))
	copy(out, s.history)
	return out
}

// AddHistory 记录一次成功下载。相同作者+文件名会更新时间并移到最前。
func (s *Store) AddHistory(h model.HistoryEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.Time.IsZero() {
		h.Time = time.Now()
	}
	out := []model.HistoryEntry{h}
	for _, old := range s.history {
		if old.Author == h.Author && old.Filename == h.Filename && old.Bucket == h.Bucket {
			continue
		}
		out = append(out, old)
	}
	if len(out) > maxHistory {
		out = out[:maxHistory]
	}
	s.history = out
	return writeJSON(filepath.Join(s.dir, "history.json"), historyFile{Entries: s.history})
}

// AuthorOptions 返回历史作者（最近的在前）。
func (s *Store) AuthorOptions() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uniqueAuthors(s.history)
}

func uniqueAuthors(hist []model.HistoryEntry) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range hist {
		if h.Author == "" || seen[h.Author] {
			continue
		}
		seen[h.Author] = true
		out = append(out, h.Author)
	}
	return out
}

// FilenameOptions 返回某个作者下载过的文件名；author 为空时返回全部。
func (s *Store) FilenameOptions(author string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	var out []string
	for _, h := range s.history {
		if author != "" && h.Author != author {
			continue
		}
		if h.Filename == "" || seen[h.Filename] {
			continue
		}
		seen[h.Filename] = true
		out = append(out, h.Filename)
	}
	return out
}

// AuthorForFile 根据文件名回忆最近一次下载它的作者。
func (s *Store) AuthorForFile(filename string) (string, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.history {
		if h.Filename == filename {
			return h.Author, h.Time
		}
	}
	return "", time.Time{}
}

// KnownFile 返回某个作者+文件名的历史记录。
func (s *Store) KnownFile(author, filename string) *model.HistoryEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.history {
		if h.Author == author && h.Filename == filename {
			c := h
			return &c
		}
	}
	return nil
}
