package taskreg

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 收集事件的测试登记表：不节流，时间可控。
func newTestRegistry(t *testing.T) (*Registry, *[]any) {
	t.Helper()
	var events []any
	reg := New(func(name string, data any) {
		if name != EventName {
			t.Errorf("事件名应为 %s，得到 %s", EventName, name)
		}
		events = append(events, data)
	})
	reg.interval = 0
	return reg, &events
}

// 体验优化 2：长任务（导出/导入/重建/传输/统计/查询）统一登记，前端据此展示进度并提供中止。
func TestRegistryLifecycle(t *testing.T) {
	reg, events := newTestRegistry(t)
	task, ctx := reg.Start("export", "c1", "导出 users", context.Background())

	list := reg.List()
	if len(list) != 1 {
		t.Fatalf("登记后应有 1 个任务，得到 %d", len(list))
	}
	got := list[0]
	if got.ID != task.ID() || got.Kind != "export" || got.ConnID != "c1" || got.Label != "导出 users" {
		t.Errorf("任务信息不对: %+v", got)
	}
	if got.StartedAt == 0 {
		t.Errorf("应带开始时间")
	}
	if err := ctx.Err(); err != nil {
		t.Errorf("刚登记的 ctx 不应已取消: %v", err)
	}

	task.SetProgress(10, 100, "copy")
	if cur := reg.List()[0]; cur.Current != 10 || cur.Total != 100 || cur.Phase != "copy" {
		t.Errorf("进度未更新: %+v", cur)
	}

	if !reg.Cancel(task.ID()) {
		t.Fatalf("Cancel 应返回 true")
	}
	if cause := context.Cause(ctx); !errors.Is(cause, ErrCancelled) {
		t.Errorf("取消原因应为 ErrCancelled，得到 %v", cause)
	}
	if !reg.List()[0].Cancelling {
		t.Errorf("取消后任务应标记为正在取消，直到它真正结束")
	}

	task.Done()
	if n := len(reg.List()); n != 0 {
		t.Errorf("Done 后应注销，还剩 %d 个", n)
	}
	if err := ctx.Err(); err == nil {
		t.Errorf("Done 后 ctx 应已取消（释放资源）")
	}
	// 登记、进度、取消、结束各发一次快照
	if len(*events) != 4 {
		t.Errorf("应发出 4 次事件，得到 %d", len(*events))
	}
	if snapshot, ok := (*events)[0].([]Info); !ok || len(snapshot) != 1 {
		t.Errorf("事件数据应是任务清单快照，得到 %#v", (*events)[0])
	}
}

func TestRegistryCancelRules(t *testing.T) {
	reg, _ := newTestRegistry(t)
	a, ctxA := reg.Start("import", "c1", "a", context.Background())
	b, ctxB := reg.Start("export", "c2", "b", context.Background())
	c, ctxC := reg.Start("count", "c1", "c", context.Background())

	if n := reg.CancelConn("c1"); n != 2 {
		t.Errorf("按连接取消应命中 2 个，得到 %d", n)
	}
	if ctxA.Err() == nil || ctxC.Err() == nil {
		t.Errorf("c1 的任务应已取消")
	}
	if ctxB.Err() != nil {
		t.Errorf("c2 的任务不应受影响")
	}
	if reg.Cancel("nope") {
		t.Errorf("取消不存在的任务应返回 false")
	}
	a.Done()
	c.Done()
	if n := len(reg.List()); n != 1 || reg.List()[0].ID != b.ID() {
		t.Errorf("应只剩 c2 的任务，得到 %d 个: %+v", n, reg.List())
	}
	b.Done()
	b.Done() // 重复调用不 panic、不再发事件
	if n := len(reg.List()); n != 0 {
		t.Errorf("全部结束后应为空，得到 %d", n)
	}
}

func TestRegistryParentCancelAndListOrder(t *testing.T) {
	reg, _ := newTestRegistry(t)
	parent, cancelParent := context.WithCancel(context.Background())
	first, ctxA := reg.Start("query", "c1", "first", parent)
	reg.Start("query", "c1", "second", parent)
	if list := reg.List(); len(list) != 2 || list[0].ID != first.ID() {
		t.Fatalf("清单应按登记顺序: %+v", list)
	}
	cancelParent()
	if ctxA.Err() == nil {
		t.Errorf("父 ctx 取消（连接关闭）应连带取消任务")
	}
}

func TestRegistryProgressIsThrottled(t *testing.T) {
	var events int
	reg := New(func(string, any) { events++ })
	now := time.Unix(0, 0)
	reg.now = func() time.Time { return now }
	reg.interval = 150 * time.Millisecond
	task, _ := reg.Start("redesign", "c1", "t", context.Background())
	base := events
	for i := 0; i < 10; i++ {
		task.SetProgress(int64(i), 9, "copy")
	}
	if got := events - base; got != 1 {
		t.Errorf("150ms 内连续 10 次进度只应发 1 次事件，得到 %d", got)
	}
	now = now.Add(200 * time.Millisecond)
	task.SetProgress(10, 10, "copy")
	if got := events - base; got != 2 {
		t.Errorf("过了节流间隔应再发一次，得到 %d", got)
	}
	if cur := reg.List()[0]; cur.Current != 10 {
		t.Errorf("节流只影响事件，进度本身要每次更新: %+v", cur)
	}
	task.Done()
	if got := events - base; got != 3 {
		t.Errorf("结束时总应发一次最终事件，得到 %d", got)
	}
}
