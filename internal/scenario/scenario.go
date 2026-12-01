// Package scenario 定义压测场景的契约与 Plan 构造。
//
// 本包只依赖标准库（HTTP 请求构造），不依赖 slave/executor，
// 保证可以独立单测（架构文档 §1.1 规则 3）。
package scenario

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Kind 是场景类型。
type Kind string

const (
	KindGenericUpload   Kind = "generic_upload"
	KindGenericDownload Kind = "generic_download"
	KindGenericMixed    Kind = "generic_mixed"
	KindHTTPProbe       Kind = "http_probe"
	KindBaseline        Kind = "baseline"
	KindMaven           Kind = "maven"
	KindNpm             Kind = "npm"
	KindPip             Kind = "pip"
	KindDocker          Kind = "docker"
)

// Direction 是请求方向。
type Direction string

const (
	DirectionUpload   Direction = "upload"
	DirectionDownload Direction = "download"
)

// PhaseKind 是阶段的执行方式。
type PhaseKind string

const (
	PhaseSweep      PhaseKind = "sweep"      // 一次性：所有槽位各执行一次后结束
	PhaseContinuous PhaseKind = "continuous" // 循环：每个槽位无限循环直到停止
)

// 错误哨兵。
var (
	// ErrUnknownKind 表示未知的场景类型。
	ErrUnknownKind = errors.New("未知场景类型")
	// ErrInvalidSpec 表示场景参数非法。
	ErrInvalidSpec = errors.New("场景参数非法")
)

// 路径模板占位符。
//
// slaveID 是每个 slave 独有的，因此请求 URL 由 scenario 构造为模板，
// 由执行器在运行时替换成实际值（架构文档未规定 URL 的拼装方式，此处显式约定）。
const (
	TaskIDPlaceholder  = "{task_id}"
	SlaveIDPlaceholder = "{slave_id}"
	IndexPlaceholder   = "{index}"
)

// FilePathPrefix 是仓库内数据文件的路径前缀。
const FilePathPrefix = "bench"

// Spec 是构造 Plan 所需的全部输入。
type Spec struct {
	Kind             Kind
	BaseURL          string
	RepoPath         string
	Credential       *Credential
	FileSize         int64
	FileCount        int
	UploadPercent    int
	UniqueUpload     bool
	UniqueUploadPath bool
	ProbeMethod      string
	ProbeHeaders     map[string]string
	// ProbeBody 是拨测请求的请求体内容。
	ProbeBody string
	// ProbeBodyType 是请求体类型：json|text|form|xml|raw；空 = 不带请求体。
	ProbeBodyType      string
	BaselineTargets    []BaselineTarget
	BaselineIterations int
	MavenRequests      []MavenRequest
}

// Credential 是目标凭据。
type Credential struct {
	Kind     string // basic|apikey|token
	Username string
	Secret   string
}

// Plan 是一次任务在单个 slave 上的执行计划。
type Plan struct {
	Kind             Kind
	UniqueUpload     bool
	UniqueUploadPath bool
	Phases           []PhasePlan
	Baseline         *BaselinePlan
	Maven            *MavenPlan
}

// PhasePlan 是一个执行阶段。
type PhasePlan struct {
	Name        string
	Kind        PhaseKind
	Concurrency int        // 该阶段的目标并发
	Slots       []SlotPlan // 槽位清单；连续阶段中每个槽位循环自己的 SlotPlan
	Seed        []SlotPlan // 仅 PhaseSweep 的「种子上传」用（混合/下载场景的前置）
}

// SlotPlan 是一个槽位要执行的动作。
type SlotPlan struct {
	Index     int
	Direction Direction
	FileIndex int // 对应文件池中的序号；-1 表示无文件（拨测）
	Request   Request
}

// Request 是一次 HTTP 请求的描述（不含 body，body 由执行器按 Direction 现场取）。
type Request struct {
	Method string
	URL    string
	Header map[string]string
	// UploadSize > 0 时，执行器从文件池取第 FileIndex 个文件作为 body。
	UploadSize int64
	// Body 是固定请求体（拨测场景用）；与 UploadSize 互斥。
	Body string
	// BodyType 是请求体类型：json|text|form|xml|raw。
	BodyType string
}

// BaselineTarget 是基线测试的一个目标。
type BaselineTarget struct {
	Name string
	URL  string
	Repo string
	// Credential 是该目标单独的凭据；为空时由任务级凭据兜底。
	Credential *Credential
	// Header 是该目标专属的请求头（per-target 认证），优先级最高。
	Header map[string]string
}

// BaselinePlan 是基线测试计划。
type BaselinePlan struct {
	Targets    []BaselineTarget
	Iterations int
	FileSize   int64
}

// Build 依据 Spec 构造 Plan。这是场景包唯一的入口。
func Build(spec Spec) (Plan, error) {
	switch spec.Kind {
	case KindGenericUpload:
		return buildGenericUpload(spec)
	case KindGenericDownload:
		return buildGenericDownload(spec)
	case KindGenericMixed:
		return buildGenericMixed(spec)
	case KindHTTPProbe:
		return buildProbe(spec)
	case KindBaseline:
		return buildBaseline(spec)
	case KindMaven, KindNpm, KindPip, KindDocker:
		return buildMaven(spec)
	default:
		return Plan{}, fmt.Errorf("%w: %q", ErrUnknownKind, spec.Kind)
	}
}

// RenderURL 把请求 URL 模板中的占位符替换为实际值。
func RenderURL(tmpl, taskID, slaveID string, index int) string {
	out := strings.ReplaceAll(tmpl, TaskIDPlaceholder, url.PathEscape(taskID))
	out = strings.ReplaceAll(out, SlaveIDPlaceholder, url.PathEscape(slaveID))
	out = strings.ReplaceAll(out, IndexPlaceholder, strconv.Itoa(index))
	return out
}

// ArtifactoryContextPath 是 Artifactory 的默认上下文根。
const ArtifactoryContextPath = "/artifactory"

// NormalizeArtifactoryBase 规范化 Artifactory 目标的基础地址：
// 去掉结尾的 /artifactory（及尾部斜杠），返回不含上下文根的地址。
//
// 用户填写目标时习惯写完整地址（含 /artifactory），但同一台 Artifactory
// 的多个上下文根（如 /artifactory/api/xxx）需要复用这个地址。
// 存储层统一存「不含 /artifactory」的形式，压测时再由 ArtifactoryBase 补回。
func NormalizeArtifactoryBase(baseURL string) string {
	out := strings.TrimSpace(baseURL)
	out = strings.TrimRight(out, "/")
	// 大小写不敏感地匹配结尾的 /artifactory。
	if len(out) >= len(ArtifactoryContextPath) &&
		strings.EqualFold(out[len(out)-len(ArtifactoryContextPath):], ArtifactoryContextPath) {
		out = strings.TrimRight(out[:len(out)-len(ArtifactoryContextPath)], "/")
	}
	return out
}

// ArtifactoryBase 补回 Artifactory 上下文根：
// <base> → <base>/artifactory。
//
// 已经带上下文根的不重复添加。
func ArtifactoryBase(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return ""
	}
	if len(base) >= len(ArtifactoryContextPath) &&
		strings.EqualFold(base[len(base)-len(ArtifactoryContextPath):], ArtifactoryContextPath) {
		return base
	}
	return base + ArtifactoryContextPath
}

// RepoURL 拼出「仓库根 URL」：<base>/<repo>。
func RepoURL(baseURL, repoPath string) string {
	base := strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
	repo := strings.Trim(strings.TrimSpace(repoPath), "/")
	if repo == "" {
		return base
	}
	return base + "/" + repo
}

// FileURL 拼出数据文件的 URL 模板：<base>/<repo>/bench/{task_id}/{slave_id}/{index}.data。
//
// 文件序号是运行期占位符：不同槽位的差异由 RenderURL 在发起请求前替换。
func FileURL(baseURL, repoPath string) string {
	return fmt.Sprintf("%s/%s/%s/%s/%s%s",
		RepoURL(baseURL, repoPath), FilePathPrefix,
		TaskIDPlaceholder, SlaveIDPlaceholder, IndexPlaceholder, dataSuffix)
}

// dataSuffix 是数据文件扩展名。
const dataSuffix = ".data"

// AuthHeaders 依据凭据类型构造请求头。
//
// 导出供执行器复用：基线场景不走 ScenarioSpec.Credential，
// 需要在执行器侧用同一套规则构造认证头（否则带鉴权的 Artifactory 会 401）。
func AuthHeaders(cred *Credential) map[string]string {
	headers := map[string]string{}
	if cred == nil {
		return headers
	}
	switch cred.Kind {
	case "basic":
		headers["Authorization"] = "Basic " + basicToken(cred.Username, cred.Secret)
	case "apikey":
		headers["X-JFrog-Art-Api"] = cred.Secret
	case "token":
		headers["Authorization"] = "Bearer " + cred.Secret
	}
	return headers
}

// mergeHeaders 把附加请求头合并进基础请求头。
func mergeHeaders(base map[string]string, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// methodOrDefault 返回请求方法，缺省为 GET。
func methodOrDefault(method string) string {
	if method == "" {
		return http.MethodGet
	}
	return method
}

// contentTypeFor 返回请求体类型对应的 Content-Type。
func contentTypeFor(bodyType string) string {
	switch strings.ToLower(bodyType) {
	case "json":
		return "application/json"
	case "text", "txt", "plain":
		return "text/plain; charset=utf-8"
	case "form", "form-urlencoded":
		return "application/x-www-form-urlencoded"
	case "xml":
		return "application/xml"
	case "html":
		return "text/html; charset=utf-8"
	default:
		// raw / 未指定：按二进制处理。
		return "application/octet-stream"
	}
}
