package services

import (
	"reflect"
	"testing"

	"github.com/redjack/redsqlite/domain"
)

// 体验优化 1：前端按语句区间判断"光标所在语句"。空输入要返回空切片而不是 nil
// （bindings 里切片可为 null，前端要能直接当数组用）。
func TestStatementSpansService(t *testing.T) {
	svc := &QueryService{}
	got, err := svc.StatementSpans("SELECT 1;\nSELECT 2")
	if err != nil {
		t.Fatalf("StatementSpans: %v", err)
	}
	want := []domain.SqlSpan{{Start: 0, End: 9}, {Start: 10, End: 18}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StatementSpans = %v, want %v", got, want)
	}
	empty, err := svc.StatementSpans("  -- nothing")
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("空输入应返回空切片，得到 %v, %v", empty, err)
	}
}
