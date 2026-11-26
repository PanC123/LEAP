package master

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordDockerManifest(t *testing.T) {
	const configDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	const layerDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/manifests/latest"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schemaVersion": 2,
				"mediaType":     "application/vnd.docker.distribution.manifest.v2+json",
				"config":        map[string]any{"digest": configDigest},
				"layers":        []map[string]any{{"digest": layerDigest}},
			})
		case strings.Contains(r.URL.Path, "/blobs/"):
			_, _ = w.Write([]byte("blob-data"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "docker.jsonl")
	rec, err := newArtifactRecorder(path, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	sess := newDockerSession(srv.URL, nil)
	if err := recordDockerManifest(context.Background(), rec, sess, srv.URL+"/v2/team/app/manifests/latest", "team/app", true); err != nil {
		t.Fatal(err)
	}
	if rec.Count() != 3 {
		t.Fatalf("request count = %d, want 3", rec.Count())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "/manifests/latest") || !strings.Contains(string(raw), "/blobs/"+configDigest) || !strings.Contains(string(raw), "/blobs/"+layerDigest) {
		t.Fatalf("missing requests in %s", raw)
	}
}
