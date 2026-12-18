package jira

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

const (
	SourceTypeProject = "$project"
	SourceTypeSprint  = "$sprint"
	SourceTypeVersion = "$version"
)

// parseProjectKeys 解析配置中的项目 Key 列表（逗号/空格分隔）
func parseProjectKeys(cfg sdk.ConfigMap) []string {
	raw := cfg.Get("projectKeys")
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == ';' || r == '\n'
	})
	seen := map[string]struct{}{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		k := strings.ToUpper(strings.TrimSpace(p))
		if k == "" {
			continue
		}
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			out = append(out, k)
		}
	}
	return out
}

// DiscoverSyncSchema 并发动态拉取 Jira 站点/项目的全部可映射类型、优先级、自定义字段与状态
// 绝不硬编码任何 Jira 类型或自定义字段 ID；通过并发拉取确保跨公网响应稳定控制在 2~3 秒内。
func DiscoverSyncSchema(ctx context.Context, client *Client, cfg sdk.ConfigMap) *sdk.ExternalSyncSchema {
	schema := &sdk.ExternalSyncSchema{
		BoardType:   "generic",
		RefreshedAt: time.Now().UTC().Format(time.RFC3339),
	}

	targetKeys := parseProjectKeys(cfg)

	// 第一阶段：站点级元数据并发拉取（项目列表 + 优先级 + 全部字段）
	var (
		projects   []Project
		priorities []Priority
		fields     []FieldMeta
		stage1WG   sync.WaitGroup
	)
	stage1WG.Add(3)
	go func() {
		defer stage1WG.Done()
		if list, err := client.ListProjects(ctx); err == nil {
			projects = list
		}
	}()
	go func() {
		defer stage1WG.Done()
		if list, err := client.ListPriorities(ctx); err == nil {
			priorities = list
		}
	}()
	go func() {
		defer stage1WG.Done()
		if list, err := client.ListFields(ctx); err == nil {
			fields = list
		}
	}()
	stage1WG.Wait()

	for _, p := range projects {
		schema.Projects = append(schema.Projects, sdk.ConfigFieldOption{
			Value: p.Key,
			Label: fmt.Sprintf("%s (%s)", p.Name, p.Key),
		})
	}
	if len(targetKeys) == 0 && len(projects) > 0 {
		targetKeys = []string{projects[0].Key}
	}

	// 1. 规划对象：Project 始终可映射
	schema.SourceTypes = append(schema.SourceTypes, sdk.ExternalSyncSourceType{
		ID:       SourceTypeProject,
		Name:     "Project",
		SubLabel: "项目",
		Kind:     "project",
	})

	// 第二阶段：项目级元数据全并发拉取（看板+Sprint 探测、版本、项目工单类型、状态）
	var (
		mu              sync.Mutex
		hasScrum        bool
		hasVersions     bool
		detectedBoard   string
		projIssueTypes  []IssueType
		projStatuses    []string
		stage2WG        sync.WaitGroup
	)
	for _, pk := range targetKeys {
		projectKey := pk
		stage2WG.Add(4)
		go func() {
			defer stage2WG.Done()
			boards, bErr := client.ListBoards(ctx, projectKey)
			if bErr != nil || len(boards) == 0 {
				return
			}
			localScrum := false
			for _, b := range boards {
				if strings.EqualFold(b.Type, "scrum") {
					localScrum = true
					break
				}
				if strings.EqualFold(b.Type, "simple") {
					if _, spErr := client.ListBoardSprints(ctx, b.ID, "active,future"); spErr == nil {
						localScrum = true
						break
					}
				}
			}
			mu.Lock()
			if localScrum {
				hasScrum = true
			} else if detectedBoard == "" {
				if strings.EqualFold(boards[0].Type, "simple") {
					detectedBoard = "kanban"
				} else {
					detectedBoard = strings.ToLower(boards[0].Type)
				}
			}
			mu.Unlock()
		}()
		go func() {
			defer stage2WG.Done()
			if versions, vErr := client.ListProjectVersions(ctx, projectKey); vErr == nil && len(versions) > 0 {
				mu.Lock()
				hasVersions = true
				mu.Unlock()
			}
		}()
		go func() {
			defer stage2WG.Done()
			if proj, pErr := client.GetProject(ctx, projectKey); pErr == nil && len(proj.IssueTypes) > 0 {
				mu.Lock()
				projIssueTypes = append(projIssueTypes, proj.IssueTypes...)
				mu.Unlock()
			}
		}()
		go func() {
			defer stage2WG.Done()
			if statuses, sErr := client.ListProjectStatuses(ctx, projectKey); sErr == nil && len(statuses) > 0 {
				mu.Lock()
				projStatuses = append(projStatuses, statuses...)
				mu.Unlock()
			}
		}()
	}
	stage2WG.Wait()

	if hasScrum {
		schema.BoardType = "scrum"
		schema.SourceTypes = append(schema.SourceTypes, sdk.ExternalSyncSourceType{
			ID:       SourceTypeSprint,
			Name:     "Sprint",
			SubLabel: "迭代",
			Kind:     "sprint",
			AllowFieldModes: []sdk.ConfigFieldOption{
				{Value: "field:sprintLabel", Label: "仅写入迭代标签（sprintLabel）"},
			},
		})
	} else if detectedBoard != "" {
		schema.BoardType = detectedBoard
	}
	if hasVersions {
		schema.SourceTypes = append(schema.SourceTypes, sdk.ExternalSyncSourceType{
			ID:       SourceTypeVersion,
			Name:     "Fix Version",
			SubLabel: "发布版本",
			Kind:     "version",
			AllowFieldModes: []sdk.ConfigFieldOption{
				{Value: "field:目标版本", Label: "仅写入扩展属性（目标版本）"},
			},
		})
	}

	// 3. 汇总去重 Issue Types（若项目级为空则兜底拉取站点级）
	seenIssueTypes := map[string]struct{}{}
	appendIssueTypes := func(list []IssueType) {
		for _, it := range list {
			name := strings.TrimSpace(it.Name)
			if name == "" {
				continue
			}
			if _, ok := seenIssueTypes[name]; ok {
				continue
			}
			seenIssueTypes[name] = struct{}{}
			schema.SourceTypes = append(schema.SourceTypes, sdk.ExternalSyncSourceType{
				ID:       name,
				Name:     name,
				SubLabel: "工单",
				Kind:     "issue",
			})
		}
	}
	appendIssueTypes(projIssueTypes)
	if len(seenIssueTypes) == 0 {
		if types, tErr := client.ListIssueTypes(ctx); tErr == nil {
			appendIssueTypes(types)
		}
	}

	// 4. 优先级
	for _, pr := range priorities {
		if strings.TrimSpace(pr.Name) != "" {
			schema.Priorities = append(schema.Priorities, strings.TrimSpace(pr.Name))
		}
	}

	// 5. 字段定义（将 customfield_xxxxx 自动翻译为可读名，同时保留常用标准扩展字段）
	usefulBuiltins := map[string]string{
		"components":  "Components / 模块",
		"assignee":    "Assignee / 经办人",
		"labels":      "Labels / 标签",
		"fixVersions": "Fix Versions / 修复版本",
		"reporter":    "Reporter / 报告人",
	}
	for _, f := range fields {
		if f.Custom {
			label := strings.TrimSpace(f.Name)
			if label == "" {
				label = f.ID
			} else {
				label = fmt.Sprintf("%s (%s)", label, f.ID)
			}
			schema.Fields = append(schema.Fields, sdk.ExternalSyncField{ID: f.ID, Label: label})
		} else if display, ok := usefulBuiltins[f.ID]; ok {
			schema.Fields = append(schema.Fields, sdk.ExternalSyncField{ID: f.ID, Label: display})
		}
	}

	// 6. 状态名去重
	statusSeen := map[string]struct{}{}
	for _, st := range projStatuses {
		if _, ok := statusSeen[st]; !ok {
			statusSeen[st] = struct{}{}
			schema.Statuses = append(schema.Statuses, st)
		}
	}

	return schema
}

// BuildSyncJQL 根据管理员配置的同步范围生成安全、有界的 JQL
func BuildSyncJQL(cfg sdk.ConfigMap, projectKeys []string) string {
	scope := cfg.Get("syncScope")
	if scope == "" {
		scope = "active_and_future_sprints"
	}
	if scope == "custom_jql" {
		if custom := cfg.Get("customJql"); custom != "" {
			return custom
		}
	}

	clauses := make([]string, 0, 3)
	if len(projectKeys) > 0 {
		quoted := make([]string, 0, len(projectKeys))
		for _, pk := range projectKeys {
			quoted = append(quoted, fmt.Sprintf("%q", pk))
		}
		clauses = append(clauses, fmt.Sprintf("project in (%s)", strings.Join(quoted, ", ")))
	}

	switch scope {
	case "active_sprint":
		clauses = append(clauses, "sprint in openSprints()")
	case "active_and_future_sprints":
		clauses = append(clauses, "(sprint in openSprints() OR sprint in futureSprints())")
	case "label_opt_in":
		label := cfg.Get("syncLabel")
		if label == "" {
			label = "nexuswork"
		}
		clauses = append(clauses, fmt.Sprintf("labels = %q", label))
	default: // all_open
		clauses = append(clauses, "statusCategory != Done")
	}

	return strings.Join(clauses, " AND ") + " ORDER BY updated DESC"
}

// SyncPlanResult 增量同步构造结果（复用于 ScheduledJob、Webhook 与试跑检测）
type SyncPlanResult struct {
	Upserts      []sdk.EntityUpsertSpec
	ProjectCount int
	SprintCount  int
	VersionCount int
	IssueCount   int
	IgnoredCount int
}

// BuildIncrementalSyncPlan 拉取命中的 Jira 项目/迭代/版本/工单，按动态映射规则构造拓扑有序的 entityUpserts
func BuildIncrementalSyncPlan(ctx context.Context, client *Client, cfg sdk.ConfigMap) (*SyncPlanResult, error) {
	mapping := sdk.ParseEntityMappingConfig(cfg.Get("entityMapping"))
	plan := &SyncPlanResult{}
	if len(mapping.TypeMap) == 0 {
		return plan, nil
	}

	projectKeys := parseProjectKeys(cfg)
	allProjects, _ := client.ListProjects(ctx)
	projMap := map[string]Project{}
	for _, p := range allProjects {
		projMap[p.Key] = p
	}
	if len(projectKeys) == 0 && len(allProjects) > 0 {
		projectKeys = []string{allProjects[0].Key}
	}

	rebuildHierarchy := mapping.ShouldRebuildHierarchy()
	projTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeProject])
	sprintTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeSprint])
	versionTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeVersion])
	sprintVal := mapping.TypeMap[SourceTypeSprint]
	versionVal := mapping.TypeMap[SourceTypeVersion]

	// 1. Project 容器（拓扑最前）
	if projTarget != "" {
		for _, pk := range projectKeys {
			name := pk
			if p, ok := projMap[pk]; ok && strings.TrimSpace(p.Name) != "" {
				name = fmt.Sprintf("%s (%s)", p.Name, p.Key)
			}
			spec := sdk.EntityUpsertSpec{
				ExternalID:     pk,
				ResourceType:   ResourceTypeProject,
				ExternalURL:    client.BrowseURL(pk),
				EntityTypeKey:  projTarget,
				Title:          name,
				ExternalStatus: "active",
				Meta:           map[string]any{"jiraProjectKey": pk},
			}
			spec.SyncHash = sdk.ComputeSyncHash(map[string]any{"id": pk, "title": name})
			plan.Upserts = append(plan.Upserts, spec)
			plan.ProjectCount++
		}
	}

	// 2. Sprint 迭代容器（兼容 Classic scrum 与 Cloud Team-managed simple 看板）
	scope := cfg.Get("syncScope")
	sprintStateFilter := "active,future"
	if scope == "active_sprint" {
		sprintStateFilter = "active"
	}
	supportsAnySprint := false
	seenSprint := map[int]struct{}{}
	for _, pk := range projectKeys {
		boards, bErr := client.ListBoards(ctx, pk)
		if bErr != nil {
			continue
		}
		for _, b := range boards {
			if !strings.EqualFold(b.Type, "scrum") && !strings.EqualFold(b.Type, "simple") {
				continue
			}
			sprints, sErr := client.ListBoardSprints(ctx, b.ID, sprintStateFilter)
			if sErr != nil {
				continue
			}
			supportsAnySprint = true
			if sprintTarget == "" {
				continue
			}
			for _, sp := range sprints {
				if _, dup := seenSprint[sp.ID]; dup {
					continue
				}
				seenSprint[sp.ID] = struct{}{}
				attrs := map[string]string{}
				if sp.Goal != "" {
					attrs["迭代目标"] = sp.Goal
				}
				if sp.StartDate != "" || sp.EndDate != "" {
					attrs["起止周期"] = strings.TrimSpace(shortDate(sp.StartDate) + " ~ " + shortDate(sp.EndDate))
				}
				var parents []sdk.EntitySyncParentLink
				if rebuildHierarchy && projTarget != "" {
					parents = append(parents, sdk.EntitySyncParentLink{
						ResourceType: ResourceTypeProject,
						ExternalID:   pk,
						RelationType: "CONTAINS",
					})
				}
				spec := sdk.EntityUpsertSpec{
					ExternalID:     "sprint:" + strconv.Itoa(sp.ID),
					ResourceType:   ResourceTypeSprint,
					ExternalURL:    client.BaseURL,
					EntityTypeKey:  sprintTarget,
					Title:          sp.Name,
					Description:    sp.Goal,
					ExternalStatus: sp.State,
					Attributes:     attrs,
					ParentLinks:    parents,
					Meta:           map[string]any{"sprintId": sp.ID, "projectKey": pk},
				}
				spec.SyncHash = sdk.ComputeSyncHash(map[string]any{
					"id": sp.ID, "name": sp.Name, "state": sp.State, "goal": sp.Goal, "start": sp.StartDate, "end": sp.EndDate,
				})
				plan.Upserts = append(plan.Upserts, spec)
				plan.SprintCount++
			}
		}
	}

	// 3. Fix Version 发布版本容器
	if versionTarget != "" {
		seenVer := map[string]struct{}{}
		for _, pk := range projectKeys {
			versions, vErr := client.ListProjectVersions(ctx, pk)
			if vErr != nil {
				continue
			}
			for _, v := range versions {
				if v.Released {
					continue
				}
				vid := v.ID
				if vid == "" {
					vid = pk + ":" + v.Name
				}
				if _, dup := seenVer[vid]; dup {
					continue
				}
				seenVer[vid] = struct{}{}
				attrs := map[string]string{}
				if v.ReleaseDate != "" {
					attrs["发布日期"] = v.ReleaseDate
				}
				var parents []sdk.EntitySyncParentLink
				if rebuildHierarchy && projTarget != "" {
					parents = append(parents, sdk.EntitySyncParentLink{
						ResourceType: ResourceTypeProject,
						ExternalID:   pk,
						RelationType: "CONTAINS",
					})
				}
				spec := sdk.EntityUpsertSpec{
					ExternalID:     "version:" + vid,
					ResourceType:   ResourceTypeVersion,
					ExternalURL:    client.BrowseURL(pk),
					EntityTypeKey:  versionTarget,
					Title:          fmt.Sprintf("%s %s", pk, v.Name),
					ExternalStatus: "unreleased",
					Attributes:     attrs,
					ParentLinks:    parents,
					Meta:           map[string]any{"versionId": vid, "versionName": v.Name},
				}
				spec.SyncHash = sdk.ComputeSyncHash(map[string]any{"id": vid, "name": v.Name, "date": v.ReleaseDate})
				plan.Upserts = append(plan.Upserts, spec)
				plan.VersionCount++
			}
		}
	}

	// 4. 工单对象（若所选项目全为无 Sprint 的 Kanban/simple 看板，且范围误选了按迭代同步，自动降级为项目内全部未关闭工单）
	effectiveCfg := cfg
	if !supportsAnySprint && (scope == "" || scope == "active_sprint" || scope == "active_and_future_sprints") {
		copied := make(sdk.ConfigMap, len(cfg)+1)
		for k, v := range cfg {
			copied[k] = v
		}
		copied["syncScope"] = "all_open"
		effectiveCfg = copied
	}
	jql := BuildSyncJQL(effectiveCfg, projectKeys)
	issues, err := client.SearchIssues(ctx, jql, 40)
	if err != nil {
		return plan, err
	}

	// 将父工单尽量排到前面，确保批内 ParentLinks 一次命中
	ordered := sortIssuesParentFirst(issues)
	for _, issue := range ordered {
		upsert, ok := BuildIssueUpsert(client, issue, mapping, projTarget, sprintTarget, versionTarget, sprintVal, versionVal)
		if !ok {
			plan.IgnoredCount++
			continue
		}
		plan.Upserts = append(plan.Upserts, upsert)
		plan.IssueCount++
	}

	return plan, nil
}

// BuildIssueUpsert 将单条标准化 Jira Issue 转换为声明式 EntityUpsertSpec（复用于定时同步与实时 Webhook）
func BuildIssueUpsert(
	client *Client,
	issue Issue,
	mapping sdk.EntityMappingConfig,
	projTarget, sprintTarget, versionTarget, sprintVal, versionVal string,
) (sdk.EntityUpsertSpec, bool) {
	targetType := extractEntityTypeKey(mapping.TypeMap[issue.IssueType])
	if targetType == "" || strings.TrimSpace(issue.Key) == "" || strings.TrimSpace(issue.Summary) == "" {
		return sdk.EntityUpsertSpec{}, false
	}

	priority := "P2"
	if mappedP, ok := mapping.PriorityMap[issue.Priority]; ok && strings.TrimSpace(mappedP) != "" {
		priority = strings.ToUpper(strings.TrimSpace(mappedP))
	}

	attrs := map[string]string{
		"Jira 工单": issue.Key,
		"Jira 状态": issue.Status.Name,
	}
	if issue.Assignee != "" {
		attrs["Jira 经办人"] = issue.Assignee
	}
	for jiraFieldID, nwAttrKey := range mapping.FieldMappings {
		if strings.TrimSpace(nwAttrKey) == "" {
			continue
		}
		if val := ExtractFieldString(issue.RawFields, jiraFieldID); val != "" {
			attrs[nwAttrKey] = val
		}
	}

	// Sprint 标签同步（无论是实体模式还是纯字段模式，均回填 sprintLabel 便于看板按迭代筛选）
	sprintLabel := ""
	if issue.SprintName != "" && sprintVal != "" {
		sprintLabel = issue.SprintName
	}

	// Version 字段模式回填
	if len(issue.Versions) > 0 && strings.HasPrefix(versionVal, "field:") {
		attrName := strings.TrimSpace(strings.TrimPrefix(versionVal, "field:"))
		if attrName != "" {
			names := make([]string, 0, len(issue.Versions))
			for _, v := range issue.Versions {
				names = append(names, v.Name)
			}
			attrs[attrName] = strings.Join(names, ", ")
		}
	}

	// 多父级关系挂载（项目/上级工单 + 迭代 CONTAINS 改排切边 + 发布 RELATES_TO）
	var parents []sdk.EntitySyncParentLink
	if mapping.ShouldRebuildHierarchy() {
		if issue.ParentKey != "" {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeIssue,
				ExternalID:   issue.ParentKey,
				RelationType: "CONTAINS",
			})
		} else if projTarget != "" && issue.ProjectKey != "" {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeProject,
				ExternalID:   issue.ProjectKey,
				RelationType: "CONTAINS",
			})
		}
		if sprintTarget != "" && issue.SprintID > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType:            ResourceTypeSprint,
				ExternalID:              "sprint:" + strconv.Itoa(issue.SprintID),
				RelationType:            "CONTAINS",
				ReplaceSameResourceType: true, // Jira 改排 Sprint 时自动解除旧迭代边、挂载新迭代边
			})
		}
		if versionTarget != "" && len(issue.Versions) > 0 {
			for _, v := range issue.Versions {
				vid := v.ID
				if vid == "" {
					vid = issue.ProjectKey + ":" + v.Name
				}
				parents = append(parents, sdk.EntitySyncParentLink{
					ResourceType: ResourceTypeVersion,
					ExternalID:   "version:" + vid,
					RelationType: "RELATES_TO",
				})
			}
		}
	}

	spec := sdk.EntityUpsertSpec{
		ExternalID:     issue.Key,
		ResourceType:   ResourceTypeIssue,
		ExternalURL:    client.BrowseURL(issue.Key),
		EntityTypeKey:  targetType,
		Title:          issue.Summary,
		Description:    issue.DescMD,
		Priority:       priority,
		SprintLabel:    sprintLabel,
		DueDate:        issue.DueDate,
		ExternalStatus: issue.Status.Name,
		Attributes:     attrs,
		ParentLinks:    parents,
		Meta: map[string]any{
			"issueType":      issue.IssueType,
			"statusCategory": issue.Status.StatusCategory.Key,
			"projectKey":     issue.ProjectKey,
			"sprintId":       issue.SprintID,
		},
	}
	spec.SyncHash = sdk.ComputeSyncHash(map[string]any{
		"key":         issue.Key,
		"title":       issue.Summary,
		"desc":        issue.DescMD,
		"priority":    priority,
		"status":      issue.Status.Name,
		"sprintLabel": sprintLabel,
		"dueDate":     issue.DueDate,
		"parent":      issue.ParentKey,
		"attrs":       attrs,
	})
	return spec, true
}

func extractEntityTypeKey(val string) string {
	v := strings.TrimSpace(val)
	if strings.HasPrefix(v, "entity:") {
		return strings.TrimSpace(strings.TrimPrefix(v, "entity:"))
	}
	return ""
}

func shortDate(iso string) string {
	s := strings.TrimSpace(iso)
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

func sortIssuesParentFirst(issues []Issue) []Issue {
	withoutParent := make([]Issue, 0, len(issues))
	withParent := make([]Issue, 0, len(issues))
	for _, it := range issues {
		if it.ParentKey == "" {
			withoutParent = append(withoutParent, it)
		} else {
			withParent = append(withParent, it)
		}
	}
	return append(withoutParent, withParent...)
}
