// Package taskreg 统一登记长任务（导出/导入/表重建/跨连接传输/行数统计/查询）：
// 每个任务带可取消的 ctx、进度与标签，清单变化时经事件把快照发给前端，
// 前端用同一处界面展示进度并提供中止入口。
package taskreg

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// EventName 任务清单变化事件名；data 是当前全部任务的快照（[]Info）。
const EventName = "task:update"

// ErrCancelled 任务被用户取消时 ctx 的取消原因。
var ErrCancelled = errors.New("任务已取消")

// Info 任务的对外描述（经事件与 TaskService.ListTasks 发给前端）。
type Info struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"` // export / import / redesign / transfer / count / query
	ConnID     string `json:"connId"`
	Label      string `json:"label"`
	Phase      string `json:"phase"`
	Current    int64  `json:"current"`
	Total      int64  `json:"total"` // 0 表示总量未知
	StartedAt  int64  `json:"startedAt"`
	Cancelling bool   `json:"cancelling"` // 已请求取消，任务正在收尾
}

// Task 进行中的任务句柄：SetProgress 更新进度；任务结束时必须调用 Done。
type Task struct {
	reg      *Registry
	info     Info
	cancel   context.CancelCauseFunc
	lastEmit time.Time
}

// Registry 任务登记表。零值不可用，经 New 创建。
type Registry struct {
	mu       sync.Mutex
	order    []*Task // 按登记顺序
	seq      int     // 任务序号（ID 只增不减，注销后不复用）
	emit     func(event string, data any)
	interval time.Duration    // 同一任务两次进度事件之间的最小间隔
	now      func() time.Time // 可替换，便于测试节流
}

// New 创建登记表。emit 用于发出事件（Wails 的 Event.Emit；测试里可为 nil）。
func New(emit func(event string, data any)) *Registry {
	return &Registry{
		emit:     emit,
		interval: 150 * time.Millisecond,
		now:      time.Now,
	}
}

// Start 登记任务并派生出可取消的 ctx：parent 取消（如连接关闭）或用户取消都会结束它。
// parent 为 nil 时用 Background。
func (r *Registry) Start(kind, connID, label string, parent context.Context) (*Task, context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancelCause(parent)
	r.mu.Lock()
	r.seq++
	t := &Task{reg: r, cancel: cancel}
	t.info = Info{
		ID: fmt.Sprintf("t%d", r.seq), Kind: kind, ConnID: connID, Label: label,
		StartedAt: r.now().UnixMilli(),
	}
	r.order = append(r.order, t)
	r.mu.Unlock()
	r.notify()
	return t, ctx
}

// ID 任务标识。
func (t *Task) ID() string {
	t.reg.mu.Lock()
	defer t.reg.mu.Unlock()
	return t.info.ID
}

// SetProgress 更新进度；total 为 0 表示总量未知（只显示已处理量）。
// 进度本身每次都记录，事件按任务节流（见 Registry.interval），Done 时总会再发一次。
func (t *Task) SetProgress(current, total int64, phase string) {
	r := t.reg
	r.mu.Lock()
	t.info.Current, t.info.Total, t.info.Phase = current, total, phase
	due := r.now().Sub(t.lastEmit) >= r.interval
	if due {
		t.lastEmit = r.now()
	}
	r.mu.Unlock()
	if due {
		r.notify()
	}
}

// Done 注销任务并发最终事件；可重复调用。
func (t *Task) Done() {
	r := t.reg
	r.mu.Lock()
	kept := make([]*Task, 0, len(r.order))
	changed := false
	for _, cur := range r.order {
		if cur == t {
			changed = true
			continue
		}
		kept = append(kept, cur)
	}
	if changed {
		r.order = kept
	}
	r.mu.Unlock()
	t.cancel(nil) // 幂等；及时释放 context 资源
	if changed {
		r.notify()
	}
}

// Cancel 请求取消任务；任务保留在清单里（标记为正在取消）直到它自己结束。任务不存在时返回 false。
func (r *Registry) Cancel(id string) bool {
	r.mu.Lock()
	var t *Task
	for _, cur := range r.order {
		if cur.info.ID == id {
			t = cur
			break
		}
	}
	if t != nil {
		t.info.Cancelling = true
	}
	r.mu.Unlock()
	if t == nil {
		return false
	}
	t.cancel(ErrCancelled)
	r.notify()
	return true
}

// CancelConn 取消某个连接上的全部任务（关闭连接前调用），返回命中数。
func (r *Registry) CancelConn(connID string) int {
	r.mu.Lock()
	var hits []*Task
	for _, cur := range r.order {
		if cur.info.ConnID == connID {
			cur.info.Cancelling = true
			hits = append(hits, cur)
		}
	}
	r.mu.Unlock()
	for _, t := range hits {
		t.cancel(ErrCancelled)
	}
	if len(hits) > 0 {
		r.notify()
	}
	return len(hits)
}

// List 返回任务清单快照（按登记顺序）。
func (r *Registry) List() []Info {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Info, 0, len(r.order))
	for _, cur := range r.order {
		out = append(out, cur.info)
	}
	return out
}

// notify 把清单快照发给前端。
func (r *Registry) notify() {
	if r.emit == nil {
		return
	}
	r.emit(EventName, r.List())
}
