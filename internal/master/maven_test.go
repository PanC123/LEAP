package master

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRewriteMavenPOMRepositories(t *testing.T) {
	pom := `<project><repositories><repository><id>a</id><url>https://art.example.com/artifactory/libs</url></repository></repositories>
<pluginRepositories><pluginRepository><id>b</id><url>https://art.example.com/artifactory/plugins</url></pluginRepository></pluginRepositories></project>`
	out, n, err := rewriteMavenPOM(pom, "http://127.0.0.1:1234/record/rec")
	if err != nil {
		t.Fatalf("rewrite 失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("改写数量 = %d, 期望 2", n)
	}
	if !strings.Contains(out, base64.RawURLEncoding.EncodeToString([]byte("https://art.example.com/artifactory/libs"))) {
		t.Errorf("仓库 URL 未编码进 recorder 路径: %s", out)
	}
}

func TestMavenRecorderFollowsRedirectAndRecordsObservation(t *testing.T) {
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a.jar" {
			http.Redirect(w, r, upstream.URL+"/final.jar", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("jar-bytes"))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "requests.jsonl")
	rec, err := newMavenRecorder("rec_test", path, nil, "")
	if err != nil {
		t.Fatalf("创建 recorder 失败: %v", err)
	}
	defer rec.Close()
	base := rec.BaseURL()
	enc := base64.RawURLEncoding.EncodeToString([]byte(upstream.URL))
	resp, err := http.Get(base + "/" + enc + "/a.jar")
	if err != nil {
		t.Fatalf("请求 recorder 失败: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("recorder 最终状态 = %d", resp.StatusCode)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取录制文件失败: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, `"type":"request"`) || !strings.Contains(text, `"type":"observation"`) {
		t.Errorf("录制内容 = %s", text)
	}
	if rec.RequestCount() != 1 {
		t.Errorf("请求数 = %d", rec.RequestCount())
	}
}

// TestMavenRecordingEndToEnd 用假 mvn 脚本验证 POM 改写、recorder、请求文件与状态流转。
func TestMavenRecordingEndToEnd(t *testing.T) {
	m, _ := newTestMaster(t, true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("artifact-bytes"))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	script := filepath.Join(dir, "fake-mvn.sh")
	// 从 -f 参数后的 POM 中读出 recorder URL，再请求一个 artifact。
	content := `#!/bin/sh
pom=""
prev=""
for a in "$@"; do
  if [ "$prev" = "-f" ]; then pom="$a"; fi
  prev="$a"
done
url=$(sed -n 's:.*<url>\(.*\)</url>.*:\1:p' "$pom" | head -1)
curl -fsS "$url/artifact.jar" -o /dev/null
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Store().SetSetting("mvn_path", script); err != nil {
		t.Fatal(err)
	}
	pom := `<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>y</artifactId><version>1</version><repositories><repository><id>r</id><url>` + upstream.URL + `</url></repository></repositories></project>`
	id, err := m.maven.StartRecording(context.Background(), "test", upstream.URL, pom, "", "", nil)
	if err != nil {
		t.Fatalf("启动录制失败: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rec, err := m.maven.GetRecording(id)
		if err == nil && rec.Status != "recording" {
			if rec.Status != "ready" || rec.RequestCount == 0 {
				t.Fatalf("录制状态 = %+v", rec)
			}
			raw, _ := os.ReadFile(rec.FilePath)
			if !strings.Contains(string(raw), `"type":"request"`) {
				t.Errorf("请求文件 = %s", raw)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("录制超时")
}
