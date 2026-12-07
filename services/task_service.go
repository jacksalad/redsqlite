package services

import "github.com/redjack/redsqlite/internal/taskreg"

// TaskService 长任务清单（体验优化 2）：导出/导入/表重建/跨连接传输/行数统计/查询
// 都登记在同一个 taskreg 里，前端据此在一处展示进度并提供中止入口；
// 进度变化由后端经 task:update 事件推送，这里的查询只在页面初始化时同步一次。
type TaskService struct {
	reg *taskreg.Registry
}

// NewTaskService 创建任务清单服务。
func NewTaskService(reg *taskreg.Registry) *TaskService {
	return &TaskService{reg: reg}
}

// ListTasks 返回当前全部任务（按登记顺序）。没有任务时是空切片。
func (s *TaskService) ListTasks() ([]taskreg.Info, error) {
	return s.reg.List(), nil
}

// CancelTask 请求取消任务。任务在收尾期间仍留在清单里（标记为正在取消），直到它自己结束；
// 重复取消同一任务没有副作用。
func (s *TaskService) CancelTask(id string) error {
	if !s.reg.Cancel(id) {
		return &simpleError{"任务已结束"}
	}
	return nil
}
