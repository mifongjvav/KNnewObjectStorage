package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"KNnewObjectStorage/internal/model"
)

// IndexStore 管理每个账号的本地索引文件。
type IndexStore struct {
	mu  sync.Mutex
	dir string
}

func NewIndexStore(configDir string) (*IndexStore, error) {
	dir := filepath.Join(configDir, "indexes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建索引目录失败: %w", err)
	}
	return &IndexStore{dir: dir}, nil
}

func (s *IndexStore) path(accountID string) string {
	return filepath.Join(s.dir, safeName(accountID)+".json")
}

func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteString(fmt.Sprintf("_%x", r))
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

// Load 读取账号的本地索引；文件损坏时会备份并返回空索引。
func (s *IndexStore) Load(accountID string) (*model.LocalIndex, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := model.NewLocalIndex(accountID)
	path := s.path(accountID)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return idx, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取本地索引失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return idx, nil
	}
	if err := json.Unmarshal(data, idx); err != nil {
		backup := path + ".corrupt-" + time.Now().Format("20060102-150405")
		_ = os.Rename(path, backup)
		return model.NewLocalIndex(accountID), nil
	}
	idx.AccountID = accountID
	if idx.NextVersion < 1 {
		idx.NextVersion = idx.RemoteVersion + 1
	}
	if idx.NextVersion < 1 {
		idx.NextVersion = 1
	}
	if idx.Entries == nil {
		idx.Entries = []model.IndexEntry{}
	}
	for i := range idx.Entries {
		normalizeEntry(&idx.Entries[i])
	}
	return idx, nil
}

func (s *IndexStore) Save(idx *model.LocalIndex) error {
	if idx == nil {
		return errors.New("索引为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx.UpdatedAt = time.Now()
	if idx.NextVersion < 1 {
		idx.NextVersion = 1
	}
	if idx.Entries == nil {
		idx.Entries = []model.IndexEntry{}
	}
	return writeJSON(s.path(idx.AccountID), idx)
}

func normalizeEntry(e *model.IndexEntry) {
	if e.ID == "" {
		sum := sha256.Sum256([]byte(e.RemotePath + "|" + e.Name + "|" + e.UploadedAt.UTC().Format(time.RFC3339Nano)))
		e.ID = hex.EncodeToString(sum[:8])
	}
}

// ExportIndex 生成可以上传的索引文件。
func ExportIndex(idx *model.LocalIndex, version int) model.IndexFile {
	entries := append([]model.IndexEntry(nil), idx.Entries...)
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].UploadedAt.Before(entries[j].UploadedAt)
	})
	return model.IndexFile{
		Format:    model.IndexFormat,
		Schema:    model.IndexSchema,
		AccountID: idx.AccountID,
		Version:   version,
		UpdatedAt: time.Now(),
		Entries:   entries,
	}
}

// MergeIndex 把远端索引合并进本地索引，返回新增条目数。
func MergeIndex(dst *model.LocalIndex, src model.IndexFile) (int, error) {
	if src.Format != "" && src.Format != model.IndexFormat {
		return 0, fmt.Errorf("不认识的索引格式: %s", src.Format)
	}
	if src.AccountID != "" && dst.AccountID != "" && src.AccountID != dst.AccountID {
		return 0, fmt.Errorf("索引属于账号 %s，与当前账号 %s 不一致", src.AccountID, dst.AccountID)
	}
	byID := map[string]int{}
	byRemote := map[string]int{}
	for i := range dst.Entries {
		normalizeEntry(&dst.Entries[i])
		byID[dst.Entries[i].ID] = i
		byRemote[dst.Entries[i].RemotePath] = i
	}
	added := 0
	for _, e := range src.Entries {
		normalizeEntry(&e)
		i, ok := byID[e.ID]
		if !ok {
			if j, ok2 := byRemote[e.RemotePath]; ok2 && e.RemotePath != "" {
				i, ok = j, true
			}
		}
		if ok {
			cur := &dst.Entries[i]
			// 不覆盖本地已有的非空描述，除非远端有新的描述。
			if e.Description != "" || cur.Description == "" {
				cur.Description = e.Description
			}
			if e.Name != "" {
				cur.Name = e.Name
			}
			if e.Bucket != "" {
				cur.Bucket = e.Bucket
			}
			if e.Size > 0 {
				cur.Size = e.Size
			}
			if e.SHA256 != "" {
				cur.SHA256 = e.SHA256
			}
			cur.Privacy = cur.Privacy || e.Privacy
			cur.Compressed = cur.Compressed || e.Compressed
			if cur.UploadedAt.IsZero() {
				cur.UploadedAt = e.UploadedAt
			}
			continue
		}
		dst.Entries = append(dst.Entries, e)
		byID[e.ID] = len(dst.Entries) - 1
		if e.RemotePath != "" {
			byRemote[e.RemotePath] = len(dst.Entries) - 1
		}
		added++
	}
	if src.Version >= dst.RemoteVersion {
		dst.RemoteVersion = src.Version
	}
	if next := src.Version + 1; next > dst.NextVersion {
		dst.NextVersion = next
	}
	if dst.NextVersion < 1 {
		dst.NextVersion = 1
	}
	dst.UpdatedAt = time.Now()
	sort.SliceStable(dst.Entries, func(i, j int) bool {
		return dst.Entries[i].UploadedAt.Before(dst.Entries[j].UploadedAt)
	})
	return added, nil
}
