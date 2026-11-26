// Package master 实现 master 侧：注册表、调度、聚合、任务管理与 Web 服务。
package master

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
	"github.com/PanC123/LEAP/internal/scheduler"
	"github.com/PanC123/LEAP/internal/storage"
	"github.com/PanC123/LEAP/internal/webui"
)

// 运行参数常量。
const (
	// DefaultListen 是默认监听地址。
	DefaultListen = ":8080"
	// DefaultRampSeconds 是默认过渡时长。
	DefaultRampSeconds = 30
	// DefaultReportIntervalMs 是默认上报间隔。
	DefaultReportIntervalMs = 1000
	// DefaultSampleRetentionHours 是采样点默认保留时长。
	DefaultSampleRetentionHours = 48
	// DefaultSessionTTLHours 是会话默认有效期。
	DefaultSessionTTLHours = 12
	// flushInterval 是采样点批量落库间隔。
	flushInterval = 10 * time.Second
	// janitorInterval 是过期数据清理间隔。
	janitorInterval = time.Hour
	// snapshotInterval 是 SSE 快照节流间隔。
	snapshotInterval = time.Second
)

// 错误哨兵。
var (
	// ErrUnauthorized 表示未认证。
	ErrUnauthorized = errors.New("未认证")
)

// Config 是 master 的运行配置。
type Config struct {
	DataDir       string
	Listen        string
	LogLevel      string
	LogFormat     string
	TrustFirst    bool
	AdminPassword string
	Version       string
}

// Master 是 master 的运行时。
type Master struct {
	cfg      Config
	store    *storage.Store
	registry *Registry
	sched    *scheduler.Scheduler
	agg      *Aggregator
	tasks    *TaskManager
	events   *EventBus
	keyring  *storage.Keyring
	sessions *webui.SessionManager
	webui    *webui.Handler

	server      *http.Server
	logger      *slog.Logger
	requestLogs *requestLogWriter
	maven       *mavenManager
	artifacts   *artifactManager
}

// New 创建 master（打开数据库、装配依赖）。
func New(cfg Config) (*Master, error) {
	if cfg.DataDir == "" {
		return nil, errors.New("必须指定 --data-dir")
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	requestLogs, err := newRequestLogWriter(filepath.Join(cfg.DataDir, "request-logs"))
	if err != nil {
		return nil, err
	}

	store, err := storage.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}

	if err := store.EnsureDefaults(); err != nil {
		store.Close()
		return nil, err
	}
	mavenMgr, err := newMavenManager(store, cfg.DataDir)
	if err != nil {
		store.Close()
		return nil, err
	}
	artifactMgr, err := newArtifactManager(store, cfg.DataDir)
	if err != nil {
		store.Close()
		return nil, err
	}
	if err := resolveAdminPassword(store, cfg.AdminPassword); err != nil {
		store.Close()
		return nil, err
	}
	keyring, err := storage.NewKeyring(store)
	if err != nil {
		store.Close()
		return nil, err
	}

	// 首次启动时生成引导码（保证注册端点可用）。
	if _, err := store.EnsureBootstrapToken(); err != nil {
		store.Close()
		return nil, err
	}

	registry, err := NewRegistry(store, cfg.TrustFirst)
	if err != nil {
		store.Close()
		return nil, err
	}
	sched := scheduler.New()
	agg := NewAggregator(registry)
	events := NewEventBus()

	m := &Master{
		cfg:         cfg,
		store:       store,
		registry:    registry,
		sched:       sched,
		agg:         agg,
		events:      events,
		keyring:     keyring,
		logger:      slog.Default(),
		requestLogs: requestLogs,
		maven:       mavenMgr,
		artifacts:   artifactMgr,
	}
	m.tasks = NewTaskManager(context.Background(), store, sched, agg, registry, events, keyring)
	if err := m.tasks.LoadTask(); err != nil {
		store.Close()
		return nil, err
	}

	secret, err := crypt.RandomBytes(32)
	if err != nil {
		store.Close()
		return nil, err
	}
	m.sessions = webui.NewSessionManager(secret, DefaultSessionTTLHours*time.Hour)
	m.webui = webui.NewHandler(m.sessions)
	return m, nil
}

// Handler 返回 master 的 HTTP 路由（供测试与嵌入使用）。
func (m *Master) Handler() http.Handler {
	mux := http.NewServeMux()
	m.registerSlaveRoutes(mux)
	m.registerBrowserRoutes(mux)
	return mux
}

// Run 启动 HTTP 服务与后台循环，等待 ctx 结束。
func (m *Master) Run(ctx context.Context) error {
	mux := m.Handler()

	m.server = &http.Server{
		Addr:              m.cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	var wg sync.WaitGroup
	for _, loop := range []func(context.Context){
		m.runFlusher, m.runJanitor, m.runSnapshot, m.runOfflineWatcher,
	} {
		wg.Add(1)
		go func(fn func(context.Context)) {
			defer wg.Done()
			// 后台循环禁止裸 panic：兜底 recover 并记录日志。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("master 后台循环 panic", "err", fmt.Sprint(r))
				}
			}()
			fn(ctx)
		}(loop)
	}

	errCh := make(chan error, 1)
	go func() {
		m.logger.Info("master 已启动", "addr", m.cfg.Listen, "data_dir", m.cfg.DataDir)
		if err := m.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		wg.Wait()
		m.Close()
		return err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = m.server.Shutdown(shutdownCtx)
	wg.Wait()
	m.Close()
	return nil
}

// Close 释放资源。
func (m *Master) Close() {
	m.events.Close()
	if m.store != nil {
		_ = m.store.Close()
	}
}

// Store 暴露存储（测试用）。
func (m *Master) Store() *storage.Store { return m.store }

// Registry 暴露注册表（测试用）。
func (m *Master) Registry() *Registry { return m.registry }

// Sched 暴露调度器（测试用）。
func (m *Master) Sched() *scheduler.Scheduler { return m.sched }

// Tasks 暴露任务管理器（测试用）。
func (m *Master) Tasks() *TaskManager { return m.tasks }

// Aggregator 暴露聚合器（测试用）。
func (m *Master) Aggregator() *Aggregator { return m.agg }

// Events 暴露事件总线（测试用）。
func (m *Master) Events() *EventBus { return m.events }

// Sessions 暴露会话管理器（测试用）。
func (m *Master) Sessions() *webui.SessionManager { return m.sessions }

// runFlusher 周期把采样点批量落库。
func (m *Master) runFlusher(ctx context.Context) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.flushSamples()
		}
	}
}

// flushSamples 把内存中的采样点写入数据库。
//
// 只写「自上次落库以来的新点」——环形缓冲仍保留最近 3600 点供实时展示，
// 但不会每 10 秒把同一批点重复写一遍（那会让 sample 表按运行时间平方级膨胀）。
//
// 遍历**所有**任务 ID，而不是只看当前活跃任务：任务结束后剩余的点同样要刷入。
//
// 落库口径（架构 §7 DDL）：attempts_* / completed_ok 记**本拍增量**；
// 累计值仍在 SSE 的实时快照里（SamplePoint 的累计字段），两者用途不同。
func (m *Master) flushSamples() {
	for _, taskID := range m.agg.TaskIDs() {
		points := m.agg.TakeUnflushed(taskID)
		if len(points) == 0 {
			continue
		}
		rows := make([]storage.SampleRow, 0, len(points))
		for _, p := range points {
			rows = append(rows, storage.SampleRow{
				TaskID:            taskID,
				SlaveID:           p.SlaveID,
				TS:                p.TS,
				TargetConcurrency: p.Target,
				ActualConcurrency: p.Actual,
				AttemptsTotal:     p.AttemptsTotalDelta,
				AttemptsFailed:    p.AttemptsFailedDelta,
				CompletedOK:       p.CompletedOKDelta,
				UploadBps:         p.UploadBps,
				DownloadBps:       p.DownloadBps,
				CPUPercent:        p.CPUPercent,
				MemUsedBytes:      p.MemUsedBytes,
				DiskReadBps:       p.DiskReadBps,
				DiskWriteBps:      p.DiskWriteBps,
				NICRxBps:          p.NICRxBps,
				NICTxBps:          p.NICTxBps,
				P50Ms:             p.P50Ms,
				P95Ms:             p.P95Ms,
				P99Ms:             p.P99Ms,
				GlobalP50Ms:       p.GlobalP50Ms,
				GlobalP95Ms:       p.GlobalP95Ms,
				GlobalP99Ms:       p.GlobalP99Ms,
				LimitReason:       p.LimitReason,
				OSDetail:          p.OSDetail,
			})
		}
		if err := m.store.UpsertSample(rows); err != nil {
			slog.Error("写入采样点失败", "err", err)
		}
	}
}

// runJanitor 周期清理过期数据。
func (m *Master) runJanitor(ctx context.Context) {
	ticker := time.NewTicker(janitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			retention := m.sampleRetention()
			cutoff := time.Now().Add(-retention)
			if n, err := m.store.DeleteExpiredSamples(cutoff); err != nil {
				slog.Error("清理过期采样点失败", "err", err)
			} else if n > 0 {
				slog.Info("已清理过期采样点", "rows", n)
			}
			m.requestLogs.Cleanup(cutoff)
		}
	}
}

// sampleRetention 返回采样点保留时长。
func (m *Master) sampleRetention() time.Duration {
	hours := DefaultSampleRetentionHours
	if raw, err := m.store.GetSetting("sample_retention_hours"); err == nil {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			hours = v
		}
	}
	return time.Duration(hours) * time.Hour
}

// runSnapshot 周期推送 SSE 快照（1Hz 节流）。
func (m *Master) runSnapshot(ctx context.Context) {
	ticker := time.NewTicker(snapshotInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			taskID := ""
			taskKind := ""
			target := 0
			if task, ok := m.tasks.Active(); ok {
				taskID = task.ID
				// 快照带上 kind：浏览器在任务启动后才连上时没有 task 事件，
				// 侧边栏「当前任务」需要靠它决定跳转到哪个页面。
				taskKind = task.Kind
				target = task.Target
			}
			snap := m.agg.Snapshot(taskID)
			snap.TaskKind = taskKind
			if taskID != "" {
				// master 重启后聚合器内存里的 targets 映射会丢失；
				// 以任务状态里的目标并发为准，避免侧边栏显示「运行中 · 并发 0」。
				snap.TargetConcurrency = target
			}
			m.events.Publish(EventMetrics, snap)
			m.events.Publish(EventSlaves, m.registry.List())
		}
	}
}

// runOfflineWatcher 周期刷新在线状态。
func (m *Master) runOfflineWatcher(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.registry.RefreshOnline()
		}
	}
}

// DefaultAdminPassword 是首次启动的固定初始密码。
//
// 设计：首次启动用固定密码（便于自动化与交接），但**必须**在 WebUI「设置 → 管理密码」中修改；
// master 不强制阻断运行，只在启动时打印醒目警告。二次启动沿用数据库里已设置的密码，
// 不再回退到默认值。
const DefaultAdminPassword = "password"

// resolveAdminPassword 初始化管理密码：参数优先，否则沿用已有密码，缺失则用固定初始密码。
//
// 密码在 DB 中只保存 PBKDF2 哈希，master 运行期不需要明文。
func resolveAdminPassword(store *storage.Store, provided string) error {
	if provided != "" {
		if err := store.SetPassword(provided); err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "master 管理密码已更新（长度 %d）。\n", len(provided))
		return nil
	}
	if store.HasPassword() {
		return nil
	}
	if err := store.SetPassword(DefaultAdminPassword); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "⚠️  首次启动使用默认管理密码：%s\n", DefaultAdminPassword)
	fmt.Fprintln(os.Stdout, "⚠️  请立即在 WebUI「设置 → 管理密码」中修改！二次启动将沿用已设置的密码。")
	return nil
}

// newEntityID 生成业务实体的 ID：<前缀>_<12 位 hex>（架构 §8.6）。
func newEntityID(prefix string) (string, error) {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 %s ID 失败: %w", prefix, err)
	}
	return prefix + "_" + hex.EncodeToString(buf), nil
}

// marshalJSON 序列化任意结构为 JSON 字符串。
func marshalJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// slogWarn 输出一条告警日志。
func slogWarn(msg string, err error) {
	slog.Warn(msg, "err", err)
}

// sortSamples 按时间升序排序采样点。
func sortSamples(points []SamplePoint) {
	sort.Slice(points, func(i, j int) bool {
		return points[i].TS.Before(points[j].TS)
	})
}

// dataDirPath 返回数据目录下的路径。
func dataDirPath(dataDir, name string) string {
	return filepath.Join(dataDir, name)
}
