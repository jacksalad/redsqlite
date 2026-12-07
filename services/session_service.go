package services

import (
	"log/slog"
	"strings"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/internal/appdata"
)

// 会话文件的尺寸上限：草稿是给下次启动恢复用的，不是备份；超限的条目直接不存
// （一条 SQL 写到 1MB 已经远超正常使用，整份文件过大只会拖慢启动）。
const (
	maxSessionDatabases = 20
	maxSessionTabs      = 100
	maxSessionSQLBytes  = 1 << 20
)

// SessionService 保存/读取上次的工作现场（体验优化 10）：前端在连接或 SQL 页签
// 变化后调用 Save，启动时 Load 后按原样恢复。
type SessionService struct {
	apps *appdata.Store
}

// NewSessionService 创建会话服务。
func NewSessionService(apps *appdata.Store) *SessionService {
	return &SessionService{apps: apps}
}

// Load 返回上次保存的现场；没有记录时是零值。
func (s *SessionService) Load() domain.Session {
	return sanitizeSession(s.apps.LoadSession())
}

// Save 清洗后落盘。会话不是关键数据：写失败只记日志，不打扰用户。
func (s *SessionService) Save(sess domain.Session) {
	if err := s.apps.SaveSession(sanitizeSession(sess)); err != nil {
		slog.Warn("保存会话失败", "err", err)
	}
}

// sanitizeSession 去掉空路径与重复项、截断数量、丢弃超限草稿和所属库不在现场里的页签。
// 存下的只可能是恢复时用得上的内容，恢复逻辑（在前端）就不必再做一遍防御。
// 路径比较不区分大小写：Windows 路径本来就不区分，别的平台上一份会话里
// 也不会出现只差大小写的两个库。
func sanitizeSession(sess domain.Session) domain.Session {
	out := domain.Session{}
	seen := map[string]bool{}
	for _, db := range sess.Open {
		key := strings.ToLower(db.Path)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out.Open = append(out.Open, db)
		if len(out.Open) >= maxSessionDatabases {
			break
		}
	}
	activeKept := false
	for _, tab := range sess.Tabs {
		if !seen[strings.ToLower(tab.Path)] || len(out.Tabs) >= maxSessionTabs || len(tab.SQL) > maxSessionSQLBytes {
			continue
		}
		if !tab.Active || activeKept {
			tab.Active = false
		} else {
			activeKept = true
		}
		out.Tabs = append(out.Tabs, tab)
	}
	for _, db := range out.Open {
		if strings.EqualFold(db.Path, sess.Active) {
			out.Active = db.Path
			break
		}
	}
	return out
}
