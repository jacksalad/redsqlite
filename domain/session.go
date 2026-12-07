package domain

// Session 上次退出时的工作现场（体验优化 10）：打开着哪些库、哪个是激活的、
// SQL 页签里写了一半的语句。前端在状态变化后保存，启动时据此恢复。
type Session struct {
	Open   []SessionDB  `json:"open"`             // 打开的数据库（绝对路径，按打开顺序）
	Active string       `json:"active,omitempty"` // 激活的数据库路径
	Tabs   []SessionTab `json:"tabs,omitempty"`   // SQL 页签的草稿
}

// SessionDB 会话里的一个已打开数据库。
type SessionDB struct {
	Path string `json:"path"`
	// 上次是以只读方式打开的，恢复时保持（默认安全优先：不能悄悄把只读的库变成可写）
	ReadOnly bool `json:"readOnly,omitempty"`
}

// SessionTab 一个 SQL 页签的草稿。
type SessionTab struct {
	Path   string `json:"path"` // 所属数据库
	Title  string `json:"title,omitempty"`
	SQL    string `json:"sql"`
	Active bool   `json:"active,omitempty"` // 保存时是否是当前页签
}
