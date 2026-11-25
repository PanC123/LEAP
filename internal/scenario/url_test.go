package scenario

import "testing"

// TestNormalizeArtifactoryBase 验证：目标地址保存时去掉结尾的 /artifactory。
func TestNormalizeArtifactoryBase(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://artifactory.example.com:8081", "http://artifactory.example.com:8081"},
		{"http://artifactory.example.com:8081/", "http://artifactory.example.com:8081"},
		{"http://artifactory.example.com:8081/artifactory", "http://artifactory.example.com:8081"},
		{"http://artifactory.example.com:8081/artifactory/", "http://artifactory.example.com:8081"},
		{"http://artifactory.example.com:8081/ARTIFACTORY", "http://artifactory.example.com:8081"},
		{"  http://artifactory.example.com:8081/artifactory  ", "http://artifactory.example.com:8081"},
		// 只在结尾匹配：中间的 /artifactory 不动。
		{"http://host/artifactory/api", "http://host/artifactory/api"},
		// 空地址原样返回。
		{"", ""},
	}
	for _, c := range cases {
		if got := NormalizeArtifactoryBase(c.in); got != c.want {
			t.Errorf("NormalizeArtifactoryBase(%q) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}

// TestArtifactoryBase 验证：压测时补回 /artifactory 上下文根，且不重复添加。
func TestArtifactoryBase(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://artifactory.example.com:8081", "http://artifactory.example.com:8081/artifactory"},
		{"http://artifactory.example.com:8081/", "http://artifactory.example.com:8081/artifactory"},
		// 已经带上下文根的不重复添加。
		{"http://artifactory.example.com:8081/artifactory", "http://artifactory.example.com:8081/artifactory"},
		{"", ""},
	}
	for _, c := range cases {
		if got := ArtifactoryBase(c.in); got != c.want {
			t.Errorf("ArtifactoryBase(%q) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}

// TestNormalizeThenBaseRoundTrip 验证：规范化后再补回，结果与原始完整地址一致。
func TestNormalizeThenBaseRoundTrip(t *testing.T) {
	full := "http://artifactory.example.com:8081/artifactory"
	normalized := NormalizeArtifactoryBase(full)
	if got := ArtifactoryBase(normalized); got != full {
		t.Errorf("往返结果 = %q, 期望 %q", got, full)
	}
}
