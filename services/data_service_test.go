package services

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/redjack/redsqlite/domain"
	"github.com/redjack/redsqlite/repository"
)

// newSlowDataFixture 建一张足够大的表，让带文本过滤的取数/统计需要几百毫秒的全表扫描
// （约 200 万行），另建一张小表。单连接下，慢请求只要还在跑，同库的其他请求就得排队。
func newSlowDataFixture(t *testing.T) (*DataService, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "slow.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	store := repository.NewStore()
	info, err := store.Open(path, false, false)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db, _ := store.DB(info.ConnID)
	if _, err := db.Exec(`CREATE TABLE slow (id INTEGER PRIMARY KEY, v TEXT); CREATE TABLE small (id INTEGER PRIMARY KEY);`); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	for i := 0; i < 10; i++ {
		if _, err := db.Exec(`WITH RECURSIVE s(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM s WHERE x < 200000)
			INSERT INTO slow SELECT NULL, printf('v%08d', x) FROM s`); err != nil {
			t.Fatalf("造数据失败: %v", err)
		}
	}
	return NewDataService(store, testTasks()), info.ConnID
}

// outcome 异步请求的结果与结束时刻。
type outcome struct {
	err error
	at  time.Time
}

// waitOutcome 在限时内等待结果，超时返回 false。
func waitOutcome(ch <-chan outcome, limit time.Duration) (outcome, bool) {
	select {
	case o := <-ch:
		return o, true
	case <-time.After(limit):
		return outcome{}, false
	}
}

// 回归（P2-15）：每个连接只有一个句柄，慢请求运行期间同库的其他请求一律排队。
// 浏览场景里被取代的请求（同一张表更早的取数、过期的行数统计）结果本来就会被前端
// 按序号丢弃，却仍然占着连接——新请求到来时应立即中断它们。
func TestBrowsingRequestsSuperseded(t *testing.T) {
	if testing.Short() {
		t.Skip("造数据较慢")
	}
	svc, conn := newSlowDataFixture(t)
	const table = "slow"

	// 基线：一次带文本过滤的统计要跑多久（全表扫描）
	baseStart := time.Now()
	total, err := svc.CountTableRows(conn, table, "99", nil)
	if err != nil || total == 0 {
		t.Fatalf("基线统计失败: %d %v", total, err)
	}
	baseline := time.Since(baseStart)
	t.Logf("基线统计耗时 %v（%d 行）", baseline, total)
	if baseline < 150*time.Millisecond {
		t.Skipf("机器太快，基线 %v 不足以区分是否被中断", baseline)
	}
	// 余量：正常跑完约需一个基线；被中断应在零头内返回
	fast := baseline / 2

	// ① 新的统计中断进行中的旧统计（新统计自己仍要扫全表，耗时与基线相当；
	//    要看的是旧统计有没有在新统计开始后立即结束）
	first := make(chan outcome, 1)
	go func() {
		_, err := svc.CountTableRows(conn, table, "99", nil)
		first <- outcome{err, time.Now()}
	}()
	time.Sleep(baseline / 5)
	start := time.Now()
	if _, err := svc.CountTableRows(conn, table, "99", nil); err != nil {
		t.Fatalf("新统计失败: %v", err)
	}
	o, ok := waitOutcome(first, fast)
	if !ok || !errors.Is(o.err, ErrSuperseded) {
		t.Errorf("旧统计应被新统计立即中断并以「被取代」结束: ok=%v err=%v", ok, o.err)
	} else if led := o.at.Sub(start); led > fast {
		t.Errorf("旧统计在新统计开始后 %v 才结束（基线 %v）", led, baseline)
	}

	// ② 取数请求中断进行中的统计：翻页/改筛选不应排在过期的 COUNT 后面
	go func() {
		_, err := svc.CountTableRows(conn, table, "99", nil)
		first <- outcome{err, time.Now()}
	}()
	time.Sleep(baseline / 5)
	start = time.Now()
	data, err := svc.GetTableData(conn, domain.TableDataRequest{Table: table, PageSize: 10})
	if err != nil {
		t.Fatalf("取数失败: %v", err)
	}
	if elapsed := time.Since(start); elapsed > fast || len(data.Rows) == 0 {
		t.Errorf("取数不应等过期的统计跑完: %v（基线 %v）", elapsed, baseline)
	}
	if o, ok := waitOutcome(first, fast); !ok || !errors.Is(o.err, ErrSuperseded) {
		t.Errorf("被取数取代的统计应以「被取代」结束: ok=%v err=%v", ok, o.err)
	}

	// ③ 同一张表更早的取数被新取数中断（快速连点翻页/改排序的场景）。
	//    旧请求用无匹配的过滤词（必然扫完全表），新请求不过滤（游标分页，瞬间返回）
	firstPage := make(chan outcome, 1)
	go func() {
		_, err := svc.GetTableData(conn, domain.TableDataRequest{Table: table, PageSize: 5, Filter: "zzz"})
		firstPage <- outcome{err, time.Now()}
	}()
	time.Sleep(baseline / 5)
	start = time.Now()
	if _, err := svc.GetTableData(conn, domain.TableDataRequest{Table: table, PageSize: 5}); err != nil {
		t.Fatalf("新取数失败: %v", err)
	}
	if elapsed := time.Since(start); elapsed > fast {
		t.Errorf("新取数不应等旧取数跑完: %v（基线 %v）", elapsed, baseline)
	}
	if o, ok := waitOutcome(firstPage, fast); !ok || !errors.Is(o.err, ErrSuperseded) {
		t.Errorf("旧取数应被新取数立即中断并以「被取代」结束: ok=%v err=%v", ok, o.err)
	}

	// ④ 其他表的请求互不取代：慢表的请求在跑时取另一张小表，慢表的请求照常完成
	if _, err := svc.GetTableData(conn, domain.TableDataRequest{Table: "small", PageSize: 5}); err != nil {
		t.Fatalf("取数失败: %v", err)
	}
	slowDone := make(chan outcome, 1)
	go func() {
		_, err := svc.GetTableData(conn, domain.TableDataRequest{Table: table, PageSize: 5, Filter: "zzz"})
		slowDone <- outcome{err, time.Now()}
	}()
	time.Sleep(baseline / 5)
	if _, err := svc.GetTableData(conn, domain.TableDataRequest{Table: "small", PageSize: 5}); err != nil {
		t.Fatalf("读取另一张表失败: %v", err)
	}
	if o, ok := waitOutcome(slowDone, baseline); !ok || o.err != nil {
		t.Errorf("另一张表的取数不应中断慢表的请求: ok=%v err=%v", ok, o.err)
	}

	// ⑤ 连接关闭：进行中的统计以取消结束，而不是「被取代」
	go func() {
		_, err := svc.CountTableRows(conn, table, "99", nil)
		first <- outcome{err, time.Now()}
	}()
	time.Sleep(baseline / 5)
	if err := svc.store.CloseConn(conn); err != nil {
		t.Fatalf("关闭连接失败: %v", err)
	}
	if o, ok := waitOutcome(first, fast); !ok || o.err == nil || errors.Is(o.err, ErrSuperseded) {
		t.Errorf("连接关闭后统计应立即以取消结束且不是「被取代」: ok=%v err=%v", ok, o.err)
	}
}
