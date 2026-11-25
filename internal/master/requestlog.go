package master

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
)

// requestLogWriter 把可选的请求明细写入 master 数据目录下的 CSV 文件。
//
// 不落 SQLite：高 RPS 下逐请求入库会让数据库迅速膨胀；文件可以直接下载，
// 也便于用户用 Excel / pandas 复查。每个任务一个文件：
//
//	<data-dir>/request-logs/<task_id>.csv
type requestLogWriter struct {
	mu  sync.Mutex
	dir string
}

func newRequestLogWriter(dir string) (*requestLogWriter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建请求明细目录失败: %w", err)
	}
	return &requestLogWriter{dir: dir}, nil
}

// Path 返回任务请求明细文件路径；taskID 非法时返回空。
func (w *requestLogWriter) Path(taskID string) string {
	if taskID == "" || filepath.Base(taskID) != taskID {
		return ""
	}
	return filepath.Join(w.dir, taskID+".csv")
}

// Append 追加一批请求明细；首次写入时自动写 CSV 表头。
func (w *requestLogWriter) Append(taskID, slaveID string, records []protocol.RequestRecord) error {
	path := w.Path(taskID)
	if path == "" || len(records) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("打开请求明细文件失败: %w", err)
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	cw := csv.NewWriter(f)
	if stat.Size() == 0 {
		_ = cw.Write([]string{"ts", "task_id", "slave_id", "direction", "method", "url",
			"host", "ip", "status", "duration_ms", "bytes", "error"})
	}
	for _, rec := range records {
		if err := cw.Write([]string{
			rec.TS.Format(time.RFC3339Nano), taskID, slaveID, rec.Direction, rec.Method,
			rec.URL, rec.Host, rec.IP, strconv.Itoa(rec.Status),
			strconv.FormatFloat(rec.DurationMs, 'f', 3, 64), strconv.FormatInt(rec.Bytes, 10), rec.Error,
		}); err != nil {
			return fmt.Errorf("写请求明细失败: %w", err)
		}
	}
	cw.Flush()
	return cw.Error()
}

// Remove 删除任务的请求明细文件（任务删除时调用）。
func (w *requestLogWriter) Remove(taskID string) {
	path := w.Path(taskID)
	if path == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = os.Remove(path)
}

// Cleanup 删除早于 before 的请求明细文件。
func (w *requestLogWriter) Cleanup(before time.Time) {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(before) {
			_ = os.Remove(filepath.Join(w.dir, entry.Name()))
		}
	}
}

// Serve 返回任务请求明细 CSV；文件不存在时返回只有表头的空 CSV。
func (w *requestLogWriter) Serve(rw http.ResponseWriter, r *http.Request, taskID string) {
	path := w.Path(taskID)
	rw.Header().Set("Content-Type", "text/csv; charset=utf-8")
	rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=leap-requests-%s.csv", taskID))
	if path == "" {
		http.Error(rw, "任务 ID 非法", http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(path); err == nil {
		http.ServeFile(rw, r, path)
		return
	}
	// 没有记录（设置未开启或尚未产生请求）时下载一个只有表头的 CSV，而不是报错。
	_, _ = rw.Write([]byte("ts,task_id,slave_id,direction,method,url,host,ip,status,duration_ms,bytes,error\n"))
}
