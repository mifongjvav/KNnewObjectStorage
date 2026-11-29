package model

import "time"

const (
	AppName = "KN对象实例存储"
	Version = "1.0.0"

	IndexFormat = "knos-index"
	IndexSchema = 1

	DefaultBucket = "creation.bcmcdn.com/922/"
	// ServerMaxUploadSize 是服务端固定的单文件上限，应用内不可修改。
	ServerMaxUploadSize = int64(99_999_999)
)

// Account 是一个已登录的编程猫账号。
// 只保存登录令牌，不保存密码。
type Account struct {
	UserID      string    `json:"user_id"`
	Nickname    string    `json:"nickname,omitempty"`
	Phone       string    `json:"phone,omitempty"`
	Token       string    `json:"token"`
	AddedAt     time.Time `json:"added_at"`
	LastLoginAt time.Time `json:"last_login_at"`
}

// HistoryEntry 是一条下载历史，用来实现“作者记忆”。
type HistoryEntry struct {
	Author    string    `json:"author"`
	Filename  string    `json:"filename"`
	Bucket    string    `json:"bucket"`
	LocalPath string    `json:"local_path,omitempty"`
	Time      time.Time `json:"time"`
}

// Settings 是持久化的应用设置。
type Settings struct {
	Bucket       string `json:"bucket"`
	DownloadDir  string `json:"download_dir"`
	PrivacyDir   string `json:"privacy_dir"`
	IndexEnabled bool   `json:"index_enabled"`
	AutoZip      bool   `json:"auto_zip"`
	AutoUnzip    bool   `json:"auto_unzip"`
	// VaultCheck 是隐私密码的本地校验值（加密后的固定字符串），
	// 只用于确认用户输入的密码是否一致，密码本身不会写入磁盘。
	VaultCheck string `json:"vault_check,omitempty"`
}

// IndexEntry 描述一个已经上传到远端的文件。
type IndexEntry struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	RemotePath  string    `json:"remote_path"`
	Bucket      string    `json:"bucket,omitempty"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256,omitempty"`
	Description string    `json:"description,omitempty"`
	UploadedAt  time.Time `json:"uploaded_at"`
	Privacy     bool      `json:"privacy,omitempty"`
	Compressed  bool      `json:"compressed,omitempty"`
}

// LocalIndex 是保存在本机的索引，记录下一个要上传的远端版本号。
type LocalIndex struct {
	AccountID     string       `json:"account_id"`
	NextVersion   int          `json:"next_version"`
	RemoteVersion int          `json:"remote_version"`
	Entries       []IndexEntry `json:"entries"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

// IndexFile 是上传/下载的索引文件格式。
type IndexFile struct {
	Format    string       `json:"format"`
	Schema    int          `json:"schema"`
	AccountID string       `json:"account_id"`
	Version   int          `json:"version"`
	UpdatedAt time.Time    `json:"updated_at"`
	Entries   []IndexEntry `json:"entries"`
}

// AccountsFile 是 accounts.json 的结构。
type AccountsFile struct {
	ActiveID string    `json:"active_id"`
	Accounts []Account `json:"accounts"`
}

// NewLocalIndex 创建一个空的本地索引。
func NewLocalIndex(accountID string) *LocalIndex {
	return &LocalIndex{
		AccountID:   accountID,
		NextVersion: 1,
		Entries:     []IndexEntry{},
		UpdatedAt:   time.Now(),
	}
}

func (idx *LocalIndex) FindByID(id string) *IndexEntry {
	for i := range idx.Entries {
		if idx.Entries[i].ID == id {
			return &idx.Entries[i]
		}
	}
	return nil
}

func (idx *LocalIndex) FindByRemote(remote string) *IndexEntry {
	for i := range idx.Entries {
		if idx.Entries[i].RemotePath == remote {
			return &idx.Entries[i]
		}
	}
	return nil
}

// HasPrivacy 判断索引中是否包含隐私文件（决定上传时是否加密索引）。
func (idx *LocalIndex) HasPrivacy() bool {
	for _, e := range idx.Entries {
		if e.Privacy {
			return true
		}
	}
	return false
}

func (idx *LocalIndex) PrivacyEntries() []IndexEntry {
	var out []IndexEntry
	for _, e := range idx.Entries {
		if e.Privacy {
			out = append(out, e)
		}
	}
	return out
}
