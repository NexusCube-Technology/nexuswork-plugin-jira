package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

func TestADFToMarkdownAndBack(t *testing.T) {
	adf := map[string]any{
		"type":    "doc",
		"version": 1,
		"content": []any{
			map[string]any{
				"type":  "heading",
				"attrs": map[string]any{"level": float64(2)},
				"content": []any{
					map[string]any{"type": "text", "text": "验收标准"},
				},
			},
			map[string]any{
				"type": "paragraph",
				"content": []any{
					map[string]any{"type": "text", "text": "支持分账幂等，注意脱敏 token: Bearer secretToken1234567890"},
				},
			},
			map[string]any{
				"type": "bulletList",
				"content": []any{
					map[string]any{
						"type": "listItem",
						"content": []any{
							map[string]any{
								"type": "paragraph",
								"content": []any{
									map[string]any{
										"type":  "text",
										"text":  "幂等表唯一索引",
										"marks": []any{map[string]any{"type": "strong"}},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	md := ADFToMarkdown(adf)
	if !strings.Contains(md, "## 验收标准") || !strings.Contains(md, "- **幂等表唯一索引**") {
		t.Fatalf("ADF 转 Markdown 结果异常：\n%s", md)
	}
	if strings.Contains(md, "secretToken1234567890") {
		t.Fatalf("ADF 转 Markdown 未对敏感 Bearer Token 脱敏：\n%s", md)
	}

	roundtrip := MarkdownToADF("# 标题\n正文行")
	if roundtrip["type"] != "doc" {
		t.Fatalf("MarkdownToADF 顶层类型异常：%+v", roundtrip)
	}
}

func newMockJiraServer(t *testing.T, boardType string, apiVersion string) (*httptest.Server, *[]string) {
	t.Helper()
	var writtenComments []string
	prefix := "/rest/api/" + apiVersion

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == prefix+"/myself":
			_ = json.NewEncoder(w).Encode(UserInfo{DisplayName: "张伟", EmailAddress: "zhangwei@example.com"})
		case r.URL.Path == prefix+"/project":
			_ = json.NewEncoder(w).Encode([]Project{{ID: "10001", Key: "ENG", Name: "支付核心研发"}})
		case r.URL.Path == prefix+"/project/ENG":
			_ = json.NewEncoder(w).Encode(Project{
				ID: "10001", Key: "ENG", Name: "支付核心研发",
				IssueTypes: []IssueType{{Name: "Epic"}, {Name: "Story"}, {Name: "Bug"}, {Name: "AdminTask"}},
			})
		case r.URL.Path == prefix+"/priority":
			_ = json.NewEncoder(w).Encode([]Priority{{Name: "Highest"}, {Name: "High"}, {Name: "Medium"}})
		case r.URL.Path == prefix+"/field":
			_ = json.NewEncoder(w).Encode([]FieldMeta{
				{ID: "customfield_10016", Name: "Story Points", Custom: true},
				{ID: "components", Name: "Components", Custom: false},
			})
		case r.URL.Path == prefix+"/project/ENG/versions":
			if boardType == "scrum" {
				_ = json.NewEncoder(w).Encode([]Version{{ID: "240", Name: "v2.4.0", ReleaseDate: "2026-12-30", Released: false}})
			} else {
				_ = json.NewEncoder(w).Encode([]Version{})
			}
		case r.URL.Path == prefix+"/project/ENG/statuses":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"statuses": []Status{{Name: "To Do"}, {Name: "In Progress"}, {Name: "QA Passed"}, {Name: "Done"}}},
			})
		case r.URL.Path == "/rest/agile/1.0/board":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []Board{{ID: 1, Name: "ENG Board", Type: boardType}},
			})
		case r.URL.Path == "/rest/agile/1.0/board/1/sprint":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []Sprint{{ID: 26, Name: "Sprint 26", State: "active", StartDate: "2026-12-14T00:00:00Z", EndDate: "2026-12-27T00:00:00Z", Goal: "分账稳定"}},
			})
		case r.URL.Path == prefix+"/search/jql" || r.URL.Path == prefix+"/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issues": []map[string]any{
					{
						"id": "300", "key": "ENG-300",
						"fields": map[string]any{
							"summary":   "支付网关专项",
							"issuetype": map[string]any{"name": "Epic"},
							"status":    map[string]any{"name": "In Progress", "statusCategory": map[string]any{"key": "indeterminate"}},
							"priority":  map[string]any{"name": "Highest"},
							"project":   map[string]any{"key": "ENG"},
						},
					},
					{
						"id": "398", "key": "ENG-398",
						"fields": map[string]any{
							"summary":           "支持分账异步重试幂等校验",
							"description":       "验收标准文本",
							"issuetype":         map[string]any{"name": "Story"},
							"status":            map[string]any{"name": "QA Passed", "statusCategory": map[string]any{"key": "indeterminate"}},
							"priority":          map[string]any{"name": "Highest"},
							"project":           map[string]any{"key": "ENG"},
							"parent":            map[string]any{"key": "ENG-300"},
							"sprint":            map[string]any{"id": float64(26), "name": "Sprint 26", "state": "active"},
							"fixVersions":       []any{map[string]any{"id": "240", "name": "v2.4.0"}},
							"customfield_10016": float64(5),
							"components":        []any{map[string]any{"name": "分账结算"}},
						},
					},
					{
						"id": "88", "key": "ENG-88",
						"fields": map[string]any{
							"summary":   "行政采购杂单",
							"issuetype": map[string]any{"name": "AdminTask"},
							"status":    map[string]any{"name": "To Do", "statusCategory": map[string]any{"key": "new"}},
							"project":   map[string]any{"key": "ENG"},
						},
					},
				},
			})
		case r.URL.Path == prefix+"/issue/ENG-398":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "398", "key": "ENG-398",
				"fields": map[string]any{
					"summary":     "支持分账异步重试幂等校验",
					"description": "验收标准文本",
					"issuetype":   map[string]any{"name": "Story"},
					"status":      map[string]any{"name": "QA Passed", "statusCategory": map[string]any{"key": "indeterminate"}},
					"priority":    map[string]any{"name": "Highest"},
					"subtasks": []any{
						map[string]any{"key": "ENG-399", "fields": map[string]any{"summary": "单测", "status": map[string]any{"name": "Done", "statusCategory": map[string]any{"key": "done"}}}},
					},
					"issuelinks": []any{
						map[string]any{
							"type":        map[string]any{"name": "Blocks", "inward": "is blocked by", "outward": "blocks"},
							"inwardIssue": map[string]any{"key": "ENG-412", "fields": map[string]any{"summary": "连接池耗尽", "status": map[string]any{"name": "In Progress", "statusCategory": map[string]any{"key": "indeterminate"}}}},
						},
					},
				},
			})
		case r.URL.Path == prefix+"/issue/ENG-398/transitions":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"transitions": []Transition{
						{ID: "21", Name: "In Review", To: Status{Name: "In Review", StatusCategory: StatusCategory{Key: "indeterminate"}}},
						{ID: "31", Name: "Done", To: Status{Name: "Done", StatusCategory: StatusCategory{Key: "done"}}},
					},
				})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == prefix+"/issue/ENG-398/comment":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			writtenComments = append(writtenComments, ADFToMarkdown(body["body"]))
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	return srv, &writtenComments
}

func TestDynamicDiscoveryScrumVsKanban(t *testing.T) {
	scrumSrv, _ := newMockJiraServer(t, "scrum", "3")
	defer scrumSrv.Close()

	res, err := HandleHealth(context.Background(), sdk.HealthRequest{
		Config: sdk.ConfigMap{
			"jiraBaseUrl": scrumSrv.URL,
			"authMode":    "cloud_basic",
			"username":    "zhangwei@example.com",
			"apiToken":    "tok-123",
			"projectKeys": "ENG",
		},
	})
	if err != nil || !res.OK || res.SyncSchema == nil {
		t.Fatalf("Scrum Health 动态自省失败：res=%+v err=%v", res, err)
	}
	if res.SyncSchema.BoardType != "scrum" {
		t.Fatalf("期望探测为 scrum，实际 %s", res.SyncSchema.BoardType)
	}
	hasSprint := false
	for _, st := range res.SyncSchema.SourceTypes {
		if st.ID == SourceTypeSprint {
			hasSprint = true
		}
	}
	if !hasSprint {
		t.Fatalf("Scrum 看板应自动发现 $sprint 类型")
	}

	// 验证 Server/DC v2 Kanban 看板自动隐藏 Sprint
	kanbanSrv, _ := newMockJiraServer(t, "kanban", "2")
	defer kanbanSrv.Close()

	resK, err := HandleHealth(context.Background(), sdk.HealthRequest{
		Config: sdk.ConfigMap{
			"jiraBaseUrl": kanbanSrv.URL,
			"authMode":    "pat_bearer",
			"apiToken":    "pat-xyz",
			"projectKeys": "ENG",
		},
	})
	if err != nil || !resK.OK || resK.SyncSchema == nil {
		t.Fatalf("Kanban Health 动态自省失败：res=%+v err=%v", resK, err)
	}
	for _, st := range resK.SyncSchema.SourceTypes {
		if st.ID == SourceTypeSprint {
			t.Fatalf("Kanban 看板不应暴露 $sprint 类型")
		}
	}
}

func TestScheduledSyncMultiParentAndGuardsAndMCPRedline(t *testing.T) {
	srv, comments := newMockJiraServer(t, "scrum", "3")
	defer srv.Close()

	mappingJSON := `{"typeMap":{"$project":"entity:project","$sprint":"entity:sprint","$version":"entity:release","Epic":"entity:requirement","Story":"entity:requirement"},"priorityMap":{"Highest":"P0"},"fieldMappings":{"customfield_10016":"故事点","components":"归属模块"},"rebuildHierarchy":true}`
	cfg := sdk.ConfigMap{
		"jiraBaseUrl":          srv.URL,
		"authMode":             "cloud_basic",
		"username":             "zhangwei@example.com",
		"apiToken":             "tok-123",
		"projectKeys":          "ENG",
		"autoSyncEnabled":      "true",
		"entityMapping":        mappingJSON,
		"allowAgentTransition": "true",
		"allowAgentComment":    "true",
	}

	// 1. 定时增量同步：生成 Project + Sprint + Version + Epic + Story，自动忽略未映射 AdminTask，且 Story 携带多父级与 Sprint ReplaceSameResourceType
	jobRes, err := HandleScheduledJob(context.Background(), sdk.ScheduledJobRequest{JobKey: JobIncrementalSync, Config: cfg})
	if err != nil || !jobRes.OK {
		t.Fatalf("定时同步失败：%+v err=%v", jobRes, err)
	}
	if len(jobRes.EntityUpserts) != 5 {
		t.Fatalf("期望 5 条 entityUpserts（1项目+1迭代+1版本+2工单），实际 %d", len(jobRes.EntityUpserts))
	}
	var storySpec *sdk.EntityUpsertSpec
	for i := range jobRes.EntityUpserts {
		if jobRes.EntityUpserts[i].ExternalID == "ENG-398" {
			storySpec = &jobRes.EntityUpserts[i]
		}
	}
	if storySpec == nil {
		t.Fatalf("缺少 ENG-398 同步载荷")
	}
	if storySpec.Priority != "P0" || storySpec.SprintLabel != "Sprint 26" || storySpec.Attributes["故事点"] != "5" || storySpec.Attributes["归属模块"] != "分账结算" {
		t.Fatalf("ENG-398 动态字段映射不符：%+v", storySpec)
	}
	if len(storySpec.ParentLinks) != 3 {
		t.Fatalf("期望 ENG-398 具备 3 条关系边（Epic+Sprint+Version），实际 %+v", storySpec.ParentLinks)
	}
	foundReplaceSprint := false
	for _, pl := range storySpec.ParentLinks {
		if pl.ResourceType == ResourceTypeSprint && pl.ReplaceSameResourceType {
			foundReplaceSprint = true
		}
	}
	if !foundReplaceSprint {
		t.Fatalf("Sprint 关系边应标记 ReplaceSameResourceType=true 以支持改排无感切边")
	}

	// 2. 验证 4 条不死锁门禁
	entCtx := sdk.EntityContext{
		EntityCode:  "REQ-45",
		DirectLinks: []sdk.ExternalLinkSnapshot{{ResourceType: ResourceTypeIssue, ExternalID: "ENG-398"}},
	}
	gBlock, _ := HandleGuard(context.Background(), sdk.GuardRequest{Entity: entCtx, CapabilityKey: GuardNoUnresolvedBlockers, Config: cfg})
	if gBlock.Passed {
		t.Fatalf("存在未关闭阻塞单 ENG-412 时应拦截")
	}
	gSub, _ := HandleGuard(context.Background(), sdk.GuardRequest{Entity: entCtx, CapabilityKey: GuardSubtasksCompleted, Config: cfg})
	if !gSub.Passed {
		t.Fatalf("子任务已完成应放行，实际：%s", gSub.Message)
	}
	gReady, _ := HandleGuard(context.Background(), sdk.GuardRequest{Entity: entCtx, CapabilityKey: GuardLinkedIssuesReady, Config: cfg})
	if !gReady.Passed {
		t.Fatalf("QA Passed 应通过上线前就绪态门禁（防死锁），实际：%s", gReady.Message)
	}
	gDone, _ := HandleGuard(context.Background(), sdk.GuardRequest{Entity: entCtx, CapabilityKey: GuardAllLinkedIssuesDone, Config: cfg})
	if gDone.Passed {
		t.Fatalf("QA Passed 尚未 Done，归档收口门禁应拦截")
	}

	// 3. 验证 AI MCP 终态硬红线拦截 + 非终态放行
	doneRes, _ := HandleMCPTool(context.Background(), sdk.MCPToolRequest{
		ToolName: "transition_issue",
		Args:     map[string]any{"issueKey": "ENG-398", "targetStatus": "Done"},
		Config:   cfg,
	})
	if doneRes.OK || !strings.Contains(doneRes.Error, "安全硬红线拦截") {
		t.Fatalf("AI 尝试流转至 Done 终态必须被硬红线拦截，实际：%+v", doneRes)
	}
	nonDoneRes, _ := HandleMCPTool(context.Background(), sdk.MCPToolRequest{
		ToolName: "transition_issue",
		Args:     map[string]any{"issueKey": "ENG-398", "targetStatus": "In Review", "comment": "代码已提审"},
		Config:   cfg,
	})
	if !nonDoneRes.OK || len(*comments) == 0 || !strings.Contains((*comments)[0], nwSyncCommentMarker) {
		t.Fatalf("AI 流转非终态并附防回环评论失败：%+v comments=%v", nonDoneRes, *comments)
	}

	// 4. 验证 Webhook 防回环拦截
	whRes, err := HandleWebhook(context.Background(), sdk.WebhookRequest{
		Body:   `{"webhookEvent":"comment_created","comment":{"body":"[NexusWork AI] 进展同步 <!-- nw-sync -->"}}`,
		Config: cfg,
	})
	if err != nil || whRes.EventType != "echo_ignored" {
		t.Fatalf("带防回环标记的 Webhook 应返回 echo_ignored，实际：%+v err=%v", whRes, err)
	}
}
