package scenario

import (
	"testing"
)

func TestBuildMavenPlan(t *testing.T) {
	plan, err := Build(Spec{
		Kind: KindMaven,
		MavenRequests: []MavenRequest{
			{Method: "get", URL: "https://repo.example.com/a.jar"},
			{Method: "HEAD", URL: "https://repo.example.com/b.pom", Headers: map[string]string{"host": "bad"}},
		},
	})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if plan.Maven == nil || len(plan.Maven.Requests) != 2 {
		t.Fatalf("Plan = %+v", plan)
	}
	if plan.Maven.Requests[0].Method != "GET" || plan.Maven.Requests[0].URL == "" {
		t.Errorf("请求未规范化: %+v", plan.Maven.Requests[0])
	}
	if _, ok := plan.Maven.Requests[1].Headers["host"]; ok {
		t.Error("Host 头应被移除")
	}
}

func TestBuildMavenRejectsUnsupported(t *testing.T) {
	if _, err := Build(Spec{Kind: KindMaven, MavenRequests: []MavenRequest{{Method: "POST", URL: "https://x/a"}}}); err == nil {
		t.Fatal("POST 应被拒绝")
	}
	if _, err := Build(Spec{Kind: KindMaven}); err == nil {
		t.Fatal("空请求列表应被拒绝")
	}
}
