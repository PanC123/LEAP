package master

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PanC123/LEAP/internal/protocol"
)

func TestCollectNpmURLs(t *testing.T) {
	raw := []byte(`{
		"lockfileVersion": 3,
		"packages": {
			"": {"name": "demo"},
			"node_modules/a": {"resolved": "https://registry.example.com/a-1.0.0.tgz"},
			"node_modules/b": {"resolved": "https://registry.example.com/b-1.0.0.tgz"}
		}
	}`)
	urls, err := collectNpmURLs(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) != 2 || urls[0] != "https://registry.example.com/a-1.0.0.tgz" {
		t.Fatalf("unexpected urls: %#v", urls)
	}
}

func TestParseDockerRef(t *testing.T) {
	cases := []struct{ in, def, base, repo, tag string }{
		{"nginx:1.25", "", "https://registry-1.docker.io", "library/nginx", "1.25"},
		{"registry.example.com/team/app:1.0", "", "https://registry.example.com", "team/app", "1.0"},
		{"team/app", "https://artifactory.example.com/docker-local", "https://artifactory.example.com/docker-local", "team/app", "latest"},
		{"localhost:5000/app:dev", "", "https://localhost:5000", "app", "dev"},
	}
	for _, c := range cases {
		base, repo, tag, err := parseDockerRef(c.in, c.def)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if base != c.base || repo != c.repo || tag != c.tag {
			t.Errorf("%s: got (%s,%s,%s), want (%s,%s,%s)", c.in, base, repo, tag, c.base, c.repo, c.tag)
		}
	}
}

func TestArtifactRecorderFetch(t *testing.T) {
	var got int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got++
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "rec.jsonl")
	rec, err := newArtifactRecorder(path, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	body, status, _, err := rec.Fetch(context.Background(), http.MethodGet, srv.URL+"/a", nil, true)
	if err != nil || status != 200 || string(body) != "hello" {
		t.Fatalf("fetch: body=%q status=%d err=%v", body, status, err)
	}
	// 重复 URL 只请求一次。
	_, _, _, _ = rec.Fetch(context.Background(), http.MethodGet, srv.URL+"/a", nil, false)
	rec.Close()
	if got != 1 {
		t.Fatalf("server got %d requests, want 1", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"type":"request"`) || !strings.Contains(string(raw), `"bytes":5`) {
		t.Fatalf("unexpected jsonl: %s", raw)
	}
}

func TestArtifactRecorderAuthOnlyTargetHost(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	rec, err := newArtifactRecorder(filepath.Join(t.TempDir(), "a.jsonl"), &protocol.CredentialSpec{
		Kind: "basic", Username: "admin", Secret: "secret",
	}, srv.URL+"/artifactory/api/npm/repo")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := rec.Fetch(context.Background(), http.MethodGet, srv.URL+"/pkg.tgz", nil, false); err != nil {
		t.Fatal(err)
	}
	rec.Close()
	if gotAuth != "Basic YWRtaW46c2VjcmV0" {
		t.Fatalf("authorization = %q", gotAuth)
	}
}
