package master

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/PanC123/LEAP/internal/crypt"
	"github.com/PanC123/LEAP/internal/protocol"
	"github.com/PanC123/LEAP/internal/storage"
)

// mavenManager 管理 Maven 依赖录制（一次只允许一个录制任务）。
type mavenManager struct {
	store *storage.Store
	dir   string

	mu     sync.Mutex
	active string
}

func newMavenManager(store *storage.Store, dataDir string) (*mavenManager, error) {
	dir := filepath.Join(dataDir, "maven")
	for _, sub := range []string{"recordings", "uploads"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("创建 Maven 目录失败: %w", err)
		}
	}
	return &mavenManager{store: store, dir: dir}, nil
}

func (m *mavenManager) settingsPath() string { return filepath.Join(m.dir, "settings.xml") }

// SaveSettings 保存用户上传的 settings.xml（权限 0600）。
func (m *mavenManager) SaveSettings(raw []byte) error {
	if len(raw) == 0 || len(raw) > 2<<20 {
		return errors.New("settings.xml 为空或超过 2MB")
	}
	if !strings.Contains(string(raw), "<settings") {
		return errors.New("不是有效的 Maven settings.xml")
	}
	return os.WriteFile(m.settingsPath(), raw, 0o600)
}

// SettingsInfo 返回 settings.xml 元数据（不返回内容）。
func (m *mavenManager) SettingsInfo() map[string]any {
	info := map[string]any{"configured": false}
	if st, err := os.Stat(m.settingsPath()); err == nil {
		info["configured"] = true
		info["size"] = st.Size()
		info["updated_at"] = st.ModTime().UTC()
	}
	return info
}

// recordingDir 返回录制目录。
func (m *mavenManager) recordingDir(id string) string { return filepath.Join(m.dir, "recordings", id) }

// requestLine 是 JSONL 中的一条可回放请求。
type mavenRequestLine struct {
	Type    string            `json:"type"`
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Status  int               `json:"status,omitempty"`
	Bytes   int64             `json:"bytes,omitempty"`
	Ms      float64           `json:"duration_ms,omitempty"`
}

// observationLine 是 302 等中间跳，仅用于导出复查，不参与回放。
type mavenObservationLine struct {
	Type   string `json:"type"`
	From   string `json:"from"`
	To     string `json:"to"`
	Status int    `json:"status"`
}

// StartRecording 创建并异步执行一次 Maven 依赖录制。
func (m *mavenManager) StartRecording(ctx context.Context, name, domain, pomXML, gavcs, repo string, cred *protocol.CredentialSpec) (string, error) {
	name = strings.TrimSpace(name)
	domain = strings.TrimRight(strings.TrimSpace(domain), "/")
	if name == "" {
		name = "Maven 录制"
	}
	if domain == "" {
		return "", errors.New("目标域名不能为空")
	}
	if !strings.HasPrefix(domain, "http://") && !strings.HasPrefix(domain, "https://") {
		return "", errors.New("目标域名必须以 http:// 或 https:// 开头")
	}
	if strings.TrimSpace(pomXML) == "" && strings.TrimSpace(gavcs) == "" {
		return "", errors.New("必须提供 POM 或 GAVC 列表")
	}
	if strings.TrimSpace(pomXML) == "" && strings.TrimSpace(repo) == "" {
		return "", errors.New("GAVC 模式必须提供仓库地址")
	}

	m.mu.Lock()
	if m.active != "" {
		id := m.active
		m.mu.Unlock()
		return "", fmt.Errorf("已有 Maven 录制任务 %s 正在运行", id)
	}
	id, err := crypt.NewID("mvn")
	if err != nil {
		m.mu.Unlock()
		return "", err
	}
	m.active = id
	m.mu.Unlock()

	dir := m.recordingDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.release(id)
		return "", err
	}
	now := time.Now().UTC()
	rec := storage.MavenRecording{
		ID: id, Name: name, Domain: domain, Status: "recording",
		Source:   map[bool]string{true: "pom", false: "gavc"}[strings.TrimSpace(pomXML) != ""],
		FilePath: filepath.Join(dir, "requests.jsonl"), CreatedAt: now, UpdatedAt: now,
	}
	if err := m.store.UpsertMavenRecording(rec); err != nil {
		m.release(id)
		return "", err
	}

	go m.runRecording(context.WithoutCancel(ctx), rec, pomXML, gavcs, repo, cred)
	return id, nil
}

func (m *mavenManager) release(id string) {
	m.mu.Lock()
	if m.active == id {
		m.active = ""
	}
	m.mu.Unlock()
}

// runRecording 执行一次真实的 mvn dependency:go-offline，并通过本地 recorder 录制请求。
func (m *mavenManager) runRecording(ctx context.Context, rec storage.MavenRecording, pomXML, gavcs, repo string, cred *protocol.CredentialSpec) {
	defer m.release(rec.ID)
	dir := m.recordingDir(rec.ID)
	fail := func(err error) {
		rec.Status = "failed"
		rec.Error = err.Error()
		rec.UpdatedAt = time.Now().UTC()
		_ = m.store.UpsertMavenRecording(rec)
	}
	pom, err := buildMavenPOM(pomXML, gavcs, repo, rec.Domain)
	if err != nil {
		fail(err)
		return
	}

	// 启动本地 recorder，先拿到随机端口，再改写 POM 中的仓库 URL。
	recorder, err := newMavenRecorder(rec.ID, filepath.Join(dir, "requests.jsonl"), cred, rec.Domain)
	if err != nil {
		fail(err)
		return
	}
	defer recorder.Close()

	base := recorder.BaseURL()
	rewritten, rewrittenCount, err := rewriteMavenPOM(pom, base)
	if err != nil {
		fail(err)
		return
	}
	if rewrittenCount == 0 {
		// POM 没有显式 repository 时，用 UI 提供的默认仓库地址兜底。
		defaultRepo := strings.TrimSpace(repo)
		if defaultRepo == "" {
			defaultRepo = strings.TrimRight(rec.Domain, "/")
		}
		rewritten, err = addDefaultMavenRepository(rewritten, base, defaultRepo)
		if err != nil {
			fail(err)
			return
		}
	}
	pomPath := filepath.Join(dir, "pom.xml")
	if err := os.WriteFile(pomPath, []byte(rewritten), 0o644); err != nil {
		fail(err)
		return
	}

	temp, err := os.MkdirTemp("", "leap-maven-*")
	if err != nil {
		fail(err)
		return
	}
	defer os.RemoveAll(temp)
	settingsPath := filepath.Join(temp, "settings.xml")
	settings, err := m.buildSettings(base)
	if err != nil {
		fail(err)
		return
	}
	if err := os.WriteFile(settingsPath, []byte(settings), 0o600); err != nil {
		fail(err)
		return
	}

	timeout := 20 * time.Minute
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	mvn := m.setting("mvn_path", "mvn")
	args := []string{"-B", "-ntp", "-s", settingsPath,
		"-Dmaven.repo.local=" + filepath.Join(temp, "repo"),
		"-f", pomPath, "dependency:go-offline", "-DskipTests"}
	cmd := exec.CommandContext(runCtx, mvn, args...)
	cmd.Dir = temp
	cmd.Env = os.Environ()
	if javaHome := strings.TrimSpace(m.setting("java_home", "")); javaHome != "" {
		cmd.Env = append(cmd.Env, "JAVA_HOME="+javaHome,
			"PATH="+filepath.Join(javaHome, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var logBuf strings.Builder
	cmd.Stdout = &logBuf
	cmd.Stderr = &logBuf
	runErr := cmd.Run()
	_ = os.WriteFile(filepath.Join(dir, "mvn.log"), []byte(logBuf.String()), 0o644)

	count := recorder.RequestCount()
	if runErr != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			fail(fmt.Errorf("Maven 录制超时（%s）", timeout))
		} else {
			fail(fmt.Errorf("Maven 执行失败: %v（详见 mvn.log）", runErr))
		}
		return
	}
	if count == 0 {
		fail(errors.New("Maven 执行完成但没有录制到任何请求"))
		return
	}
	rec.Status = "ready"
	rec.RequestCount = count
	rec.UpdatedAt = time.Now().UTC()
	_ = m.store.UpsertMavenRecording(rec)
}

func (m *mavenManager) setting(key, fallback string) string {
	if v, err := m.store.GetSetting(key); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

// buildSettings 读取用户 settings.xml，移除 mirrors（避免覆盖已改写的 POM 仓库），并保留 servers/proxies。
func (m *mavenManager) buildSettings(base string) (string, error) {
	raw, err := os.ReadFile(m.settingsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return `<?xml version="1.0" encoding="UTF-8"?><settings xmlns="http://maven.apache.org/SETTINGS/1.0.0"></settings>`, nil
		}
		return "", err
	}
	s := string(raw)
	// 用户 mirror 会把 POM 仓库 URL 覆盖回原地址，导致绕过 recorder；录制时清空。
	reMirrors := regexp.MustCompile(`(?s)<mirrors\b[^>]*>.*?</mirrors>`)
	s = reMirrors.ReplaceAllString(s, "<mirrors></mirrors>")
	// settings 里的 profile repositories 也要改写到 recorder。
	if rewritten, n, err := rewriteMavenPOM(s, base); err == nil && n > 0 {
		s = rewritten
	}
	// 插件/Maven 自身依赖通常走 central；也把 central 指到 recorder，
	// 否则这部分请求会绕过录制。POM 中显式声明的仓库已单独改写。
	central := "https://repo.maven.apache.org/maven2"
	enc := base64.RawURLEncoding.EncodeToString([]byte(central))
	mirror := "<mirror><id>leap-central</id><mirrorOf>central</mirrorOf><url>" + base + "/" + enc + "</url></mirror>"
	if strings.Contains(s, "<mirrors>") {
		s = strings.Replace(s, "<mirrors>", "<mirrors>"+mirror, 1)
	} else if strings.Contains(s, "</settings>") {
		s = strings.Replace(s, "</settings>", "<mirrors>"+mirror+"</mirrors></settings>", 1)
	}
	return s, nil
}

// buildMavenPOM 生成 POM；GAVC 模式生成一个 synthetic POM。
func buildMavenPOM(pomXML, gavcs, repo, domain string) (string, error) {
	if strings.TrimSpace(pomXML) != "" {
		return pomXML, nil
	}
	repoURL := strings.TrimRight(strings.TrimSpace(repo), "/")
	if repoURL == "" {
		repoURL = strings.TrimRight(strings.TrimSpace(domain), "/")
	}
	var deps strings.Builder
	for i, line := range strings.Split(gavcs, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) < 3 {
			return "", fmt.Errorf("第 %d 行 GAVC 非法：%s", i+1, line)
		}
		g, a, v := parts[0], parts[1], parts[2]
		classifier, typ := "", ""
		if len(parts) > 3 {
			classifier = parts[3]
		}
		if len(parts) > 4 {
			typ = parts[4]
		}
		deps.WriteString("<dependency><groupId>" + xmlEscape(g) + "</groupId><artifactId>" + xmlEscape(a) +
			"</artifactId><version>" + xmlEscape(v) + "</version>")
		if classifier != "" {
			deps.WriteString("<classifier>" + xmlEscape(classifier) + "</classifier>")
		}
		if typ != "" {
			deps.WriteString("<type>" + xmlEscape(typ) + "</type>")
		}
		deps.WriteString("</dependency>")
	}
	if deps.Len() == 0 {
		return "", errors.New("GAVC 列表为空")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.jfrog.leap</groupId>
  <artifactId>maven-record</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <repositories><repository><id>leap-repo</id><url>` + xmlEscape(repoURL) + `</url></repository></repositories>
  <pluginRepositories><pluginRepository><id>leap-plugin-repo</id><url>` + xmlEscape(repoURL) + `</url></pluginRepository></pluginRepositories>
  <dependencies>` + deps.String() + `</dependencies>
</project>`, nil
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// addDefaultMavenRepository 在 POM 没有声明仓库时注入一个默认 repository。
func addDefaultMavenRepository(pom, recorderBase, repoURL string) (string, error) {
	repoURL = strings.TrimSpace(repoURL)
	if repoURL == "" {
		return "", errors.New("POM 未声明 repository，且未提供默认仓库地址")
	}
	if !strings.Contains(pom, "</project>") {
		return "", errors.New("POM 缺少 </project>")
	}
	enc := base64.RawURLEncoding.EncodeToString([]byte(repoURL))
	block := "<repositories><repository><id>leap-default</id><url>" + recorderBase + "/" + enc +
		"</url></repository></repositories><pluginRepositories><pluginRepository><id>leap-default</id><url>" +
		recorderBase + "/" + enc + "</url></pluginRepository></pluginRepositories>"
	return strings.Replace(pom, "</project>", block+"\n</project>", 1), nil
}

var repoBlockRe = regexp.MustCompile(`(?s)(<(?i:repository|pluginRepository)\b[^>]*>.*?<url>)(.*?)(</url>.*?</(?i:repository|pluginRepository)>)`)

// rewriteMavenPOM 把 repository/pluginRepository 的 URL 改写为 recorder URL。
// recorder URL 中带 base64(原始仓库 URL)，因此多个仓库/路径不会丢。
func rewriteMavenPOM(pom, recorderBase string) (string, int, error) {
	if !strings.Contains(pom, "<project") && !strings.Contains(pom, "<settings") {
		return pom, 0, errors.New("不是有效的 Maven XML")
	}
	count := 0
	out := repoBlockRe.ReplaceAllStringFunc(pom, func(block string) string {
		sub := repoBlockRe.FindStringSubmatch(block)
		if len(sub) != 4 {
			return block
		}
		orig := strings.TrimSpace(sub[2])
		if orig == "" || strings.Contains(orig, "${") {
			return block
		}
		enc := base64.RawURLEncoding.EncodeToString([]byte(orig))
		count++
		return sub[1] + recorderBase + "/" + enc + sub[3]
	})
	if count > 0 {
		return out, count, nil
	}
	return out, 0, nil
}

// mavenRecorder 把 Maven 请求转发到上游并记录；302 由 recorder 跟随，
// 原始请求用于回放，跳到 CDN 的中间跳只写入 observations。
type mavenRecorder struct {
	id       string
	file     *os.File
	mu       sync.Mutex
	reqs     int
	server   *http.Server
	listener net.Listener
	client   *http.Client
	auth     map[string]string
	authHost string
}

func newMavenRecorder(id, path string, cred *protocol.CredentialSpec, domain string) (*mavenRecorder, error) {
	auth, authHost := recordingAuth(cred, domain)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		ln.Close()
		return nil, err
	}
	r := &mavenRecorder{
		id: id, file: f, listener: ln, auth: auth, authHost: authHost,
		client: &http.Client{
			Transport: &http.Transport{DisableCompression: true},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/record/"+id+"/", r.handle)
	r.server = &http.Server{Handler: mux}
	go func() { _ = r.server.Serve(ln) }()
	return r, nil
}

func (r *mavenRecorder) BaseURL() string {
	return "http://" + r.listener.Addr().String() + "/record/" + r.id
}
func (r *mavenRecorder) RequestCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reqs
}
func (r *mavenRecorder) Close() {
	_ = r.server.Close()
	_ = r.file.Close()
}

func (r *mavenRecorder) writeLine(v any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	line, _ := json.Marshal(v)
	_, _ = r.file.Write(append(line, '\n'))
	_ = r.file.Sync()
}

func (r *mavenRecorder) handle(w http.ResponseWriter, req *http.Request) {
	prefix := "/record/" + r.id + "/"
	rest := strings.TrimPrefix(req.URL.EscapedPath(), prefix)
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		http.Error(w, "bad recorder path", http.StatusBadRequest)
		return
	}
	rawBase, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		http.Error(w, "bad upstream", http.StatusBadRequest)
		return
	}
	upstream, err := url.Parse(string(rawBase))
	if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") {
		http.Error(w, "bad upstream", http.StatusBadRequest)
		return
	}
	upstream.Path = strings.TrimRight(upstream.Path, "/") + "/" + parts[1]
	upstream.RawQuery = req.URL.RawQuery

	headers := make(map[string]string)
	for k, vals := range req.Header {
		if isHopHeader(k) || strings.EqualFold(k, "host") || strings.EqualFold(k, "cookie") || strings.EqualFold(k, "authorization") {
			continue
		}
		if len(vals) > 0 {
			headers[k] = vals[0]
		}
	}

	start := time.Now()
	method := req.Method
	current := upstream.String()
	var finalStatus int
	var finalBytes int64
	var finalErr error
	var finalBody io.ReadCloser
	var finalHeader http.Header
	for hop := 0; hop < 10; hop++ {
		upReq, err := http.NewRequestWithContext(req.Context(), method, current, nil)
		if err != nil {
			finalErr = err
			break
		}
		for k, v := range headers {
			upReq.Header.Set(k, v)
		}
		if len(r.auth) > 0 && strings.EqualFold(upReq.URL.Host, r.authHost) && upReq.Header.Get("Authorization") == "" {
			for k, v := range r.auth {
				upReq.Header.Set(k, v)
			}
		}
		resp, err := r.client.Do(upReq)
		if err != nil {
			finalErr = err
			break
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			if loc == "" {
				finalStatus, finalHeader, finalBody = resp.StatusCode, resp.Header, resp.Body
				break
			}
			next, err := resp.Request.URL.Parse(loc)
			if err != nil {
				resp.Body.Close()
				finalErr = err
				break
			}
			r.writeLine(mavenObservationLine{Type: "observation", From: current, To: next.String(), Status: resp.StatusCode})
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusSeeOther {
				method = http.MethodGet
			}
			current = next.String()
			continue
		}
		finalStatus, finalHeader, finalBody = resp.StatusCode, resp.Header, resp.Body
		break
	}
	if finalErr != nil {
		r.writeLine(mavenRequestLine{Type: "request", Method: req.Method, URL: upstream.String(), Headers: headers,
			Status: 0, Ms: float64(time.Since(start).Microseconds()) / 1000, Bytes: 0})
		http.Error(w, finalErr.Error(), http.StatusBadGateway)
		return
	}
	if finalBody == nil {
		http.Error(w, "too many redirects", http.StatusBadGateway)
		return
	}
	defer finalBody.Close()

	for k, vals := range finalHeader {
		if isHopHeader(k) {
			continue
		}
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(finalStatus)
	finalBytes, _ = io.Copy(w, finalBody)
	r.writeLine(mavenRequestLine{Type: "request", Method: req.Method, URL: upstream.String(), Headers: headers,
		Status: finalStatus, Bytes: finalBytes, Ms: float64(time.Since(start).Microseconds()) / 1000})
	r.mu.Lock()
	r.reqs++
	r.mu.Unlock()
}

func isHopHeader(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length":
		return true
	}
	return false
}

// ListRecordings 返回录制列表。
func (m *mavenManager) ListRecordings() ([]storage.MavenRecording, error) {
	return m.store.ListMavenRecordings()
}

// GetRecording 返回一条录制。
func (m *mavenManager) GetRecording(id string) (storage.MavenRecording, error) {
	return m.store.GetMavenRecording(id)
}

// ExportPath 返回录制文件路径。
func (m *mavenManager) ExportPath(id string) string {
	rec, err := m.GetRecording(id)
	if err != nil {
		return ""
	}
	return rec.FilePath
}

// ImportRecording 导入一个已有的 JSONL 请求文件。
func (m *mavenManager) ImportRecording(name, domain string, raw []byte) (string, error) {
	if len(raw) == 0 || len(raw) > 50<<20 {
		return "", errors.New("请求文件为空或超过 50MB")
	}
	id, err := crypt.NewID("mvn")
	if err != nil {
		return "", err
	}
	dir := m.recordingDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "requests.jsonl")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return "", err
	}
	count := countMavenRequests(raw)
	if count == 0 {
		_ = os.RemoveAll(dir)
		return "", errors.New("请求文件中没有 type=request 的记录")
	}
	now := time.Now().UTC()
	rec := storage.MavenRecording{ID: id, Name: name, Domain: domain, Source: "import",
		Status: "ready", RequestCount: count, FilePath: path, CreatedAt: now, UpdatedAt: now}
	if err := m.store.UpsertMavenRecording(rec); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return id, nil
}

// ReadRequests 读取录制中的可回放请求（只保留 type=request）。
func (m *mavenManager) ReadRequests(id string) ([]mavenRequestLine, error) {
	rec, err := m.GetRecording(id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(rec.FilePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []mavenRequestLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var line mavenRequestLine
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			continue
		}
		if line.Type == "request" && line.URL != "" {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}

func countMavenRequests(raw []byte) int {
	count := 0
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		var line mavenRequestLine
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Type == "request" && line.URL != "" {
			count++
		}
	}
	return count
}

// DeleteRecording 删除录制文件与元数据。
func (m *mavenManager) DeleteRecording(id string) error {
	rec, err := m.GetRecording(id)
	if err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Dir(rec.FilePath))
	if err := m.store.DeleteMavenRecording(id); err != nil {
		return err
	}
	return nil
}

// ParseMavenRequest 校验并转换一条请求。
func (m *mavenManager) ParseMavenRequest(line mavenRequestLine) (string, string, map[string]string, error) {
	method := strings.ToUpper(strings.TrimSpace(line.Method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodHead {
		return "", "", nil, fmt.Errorf("不支持的请求方法 %s", method)
	}
	u, err := url.Parse(line.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", nil, fmt.Errorf("非法 URL %s", line.URL)
	}
	return method, line.URL, line.Headers, nil
}

// unused import guards
var _ = strconv.Itoa
