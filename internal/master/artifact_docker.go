package master

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/PanC123/LEAP/internal/protocol"
)

const dockerManifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

var wwwAuthRe = regexp.MustCompile(`(?i)^Bearer\s+(.+)$`)

type dockerSession struct {
	base   string
	client *http.Client
	token  string
	auth   map[string]string
}

type dockerManifest struct {
	MediaType string `json:"mediaType"`
	Config    struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Layers []struct {
		Digest    string   `json:"digest"`
		MediaType string   `json:"mediaType"`
		URLs      []string `json:"urls"`
	} `json:"layers"`
	Manifests []struct {
		Digest   string `json:"digest"`
		Platform struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
	} `json:"manifests"`
}

func newDockerSession(base string, auth map[string]string) *dockerSession {
	base = strings.TrimSuffix(strings.TrimSpace(base), "/")
	base = strings.TrimSuffix(base, "/v2")
	return &dockerSession{base: base, client: &http.Client{Timeout: 20 * time.Minute}, auth: auth}
}

func (d *dockerSession) authHeader() map[string]string {
	if d.token != "" {
		return map[string]string{"Authorization": "Bearer " + d.token}
	}
	return d.auth
}

// ensureToken 先做一次无记录的探测请求拿到 WWW-Authenticate，再换 token。
func (d *dockerSession) ensureToken(ctx context.Context, manifestURL, repo string) error {
	if d.token != "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", dockerManifestAccept)
	for k, v := range d.auth {
		req.Header.Set(k, v)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return nil
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	if challenge == "" {
		return errors.New("registry 要求认证但没有返回 WWW-Authenticate")
	}
	token, err := d.requestToken(ctx, challenge, repo)
	if err != nil {
		return err
	}
	d.token = token
	return nil
}

func (d *dockerSession) requestToken(ctx context.Context, challenge, repo string) (string, error) {
	m := wwwAuthRe.FindStringSubmatch(strings.TrimSpace(challenge))
	if m == nil {
		return "", fmt.Errorf("不支持的 Docker 认证方式: %s", challenge)
	}
	params := parseAuthParams(m[1])
	realm := params["realm"]
	if realm == "" {
		return "", errors.New("Docker 认证缺少 realm")
	}
	q := url.Values{}
	if v := params["service"]; v != "" {
		q.Set("service", v)
	}
	scope := params["scope"]
	if scope == "" && repo != "" {
		scope = "repository:" + repo + ":pull"
	}
	if scope != "" {
		q.Set("scope", scope)
	}
	u := realm
	if strings.Contains(u, "?") {
		u += "&" + q.Encode()
	} else {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	for k, v := range d.auth {
		req.Header.Set(k, v)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("获取 Docker token 失败: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("解析 Docker token 失败: %w", err)
	}
	if out.Token == "" {
		out.Token = out.AccessToken
	}
	if out.Token == "" {
		return "", errors.New("Docker token 响应为空")
	}
	return out.Token, nil
}

func parseAuthParams(s string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.Trim(strings.TrimSpace(kv[1]), "\"")
		out[k] = v
	}
	return out
}

func dockerAuth(cred *protocol.CredentialSpec) map[string]string {
	if cred == nil {
		return nil
	}
	switch cred.Kind {
	case "basic":
		return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(cred.Username+":"+cred.Secret))}
	case "token":
		return map[string]string{"Authorization": "Bearer " + cred.Secret}
	case "apikey":
		return map[string]string{"X-JFrog-Art-Api": cred.Secret}
	}
	return nil
}

// recordDocker 用 Registry v2 API 录制 manifest、config 与全部 layer。
// 不依赖 docker daemon，也不执行 docker pull。
func (m *artifactManager) recordDocker(ctx context.Context, rec *artifactRecorder, images, defaultBase string, cred *protocol.CredentialSpec) error {
	var refs []string
	for _, raw := range strings.Split(images, "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		refs = append(refs, raw)
	}
	if len(refs) == 0 {
		return errors.New("镜像列表为空")
	}
	for _, ref := range refs {
		base, repo, tag, err := parseDockerRef(ref, defaultBase)
		if err != nil {
			return err
		}
		sess := newDockerSession(base, dockerAuth(cred))
		manifestURL := sess.base + "/v2/" + repo + "/manifests/" + tag
		if err := sess.ensureToken(ctx, manifestURL, repo); err != nil {
			return fmt.Errorf("%s: %w", ref, err)
		}
		if err := recordDockerManifest(ctx, rec, sess, manifestURL, repo, true); err != nil {
			return fmt.Errorf("%s: %w", ref, err)
		}
	}
	return nil
}

func recordDockerManifest(ctx context.Context, rec *artifactRecorder, sess *dockerSession, manifestURL, repo string, allowIndex bool) error {
	headers := map[string]string{"Accept": dockerManifestAccept}
	for k, v := range sess.authHeader() {
		headers[k] = v
	}
	body, _, _, err := rec.Fetch(ctx, http.MethodGet, manifestURL, headers, true)
	if err != nil {
		return err
	}
	var manifest dockerManifest
	if err := json.Unmarshal(body, &manifest); err != nil {
		return fmt.Errorf("解析 Docker manifest 失败: %w", err)
	}
	if allowIndex && len(manifest.Manifests) > 0 {
		chosen := manifest.Manifests[0]
		for _, mf := range manifest.Manifests {
			if mf.Platform.OS == "linux" && mf.Platform.Architecture == "amd64" {
				chosen = mf
				break
			}
		}
		if chosen.Digest == "" {
			return errors.New("Docker index 中没有可用 manifest")
		}
		childURL := sess.base + "/v2/" + repo + "/manifests/" + chosen.Digest
		return recordDockerManifest(ctx, rec, sess, childURL, repo, false)
	}
	if manifest.Config.Digest == "" && len(manifest.Layers) == 0 {
		return errors.New("Docker manifest 中没有 config 或 layers")
	}
	blobs := make([]string, 0, len(manifest.Layers)+1)
	if manifest.Config.Digest != "" {
		blobs = append(blobs, manifest.Config.Digest)
	}
	for _, layer := range manifest.Layers {
		if layer.Digest != "" {
			blobs = append(blobs, layer.Digest)
		}
	}
	for _, digest := range blobs {
		blobURL := sess.base + "/v2/" + repo + "/blobs/" + digest
		h := map[string]string{"Accept": "application/octet-stream"}
		for k, v := range sess.authHeader() {
			h[k] = v
		}
		if _, _, _, err := rec.Fetch(ctx, http.MethodGet, blobURL, h, false); err != nil {
			return fmt.Errorf("下载 Docker blob %s 失败: %w", digest, err)
		}
	}
	return nil
}

// parseDockerRef 返回 registry 基础地址、repository、tag/digest。
// defaultBase 非空时整个输入都当作 repository，适合 Artifactory 私有 registry。
func parseDockerRef(ref, defaultBase string) (base, repo, tag string, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", "", errors.New("空镜像名")
	}
	if i := strings.Index(ref, "@"); i >= 0 {
		repo, tag = ref[:i], ref[i+1:]
	} else {
		if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
			repo, tag = ref[:i], ref[i+1:]
		} else {
			repo, tag = ref, "latest"
		}
	}
	if tag == "" {
		tag = "latest"
	}
	if defaultBase != "" {
		base = strings.TrimSuffix(defaultBase, "/")
		if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			base = "https://" + base
		}
		return strings.TrimSuffix(base, "/"), strings.TrimPrefix(repo, "/"), tag, nil
	}
	parts := strings.SplitN(repo, "/", 2)
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost") {
		base = "https://" + parts[0]
		repo = parts[1]
	} else {
		base = "https://registry-1.docker.io"
		repo = ref
		if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
			repo = repo[:i]
		}
		if !strings.Contains(repo, "/") {
			repo = "library/" + repo
		}
	}
	return base, repo, tag, nil
}
