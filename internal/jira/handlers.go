package jira

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

// RegisterHandlers 将全部 7 大切面处理器挂载到 NexusWork SDK Server
func RegisterHandlers(srv *sdk.Server) {
	srv.OnHealth = HandleHealth
	srv.OnResources = HandleResources
	srv.OnPanel = HandlePanel
	srv.OnAction = HandleAction
	srv.OnGuard = HandleGuard
	srv.OnPromptContext = HandlePromptContext
	srv.OnMCPTool = HandleMCPTool
	srv.OnEntityHook = HandleEntityHook
	srv.OnScheduledJob = HandleScheduledJob
	srv.OnWebhook = HandleWebhook
}

// HandleHealth 校验 Jira 连通性并实时自省返回双边动态映射元数据（SyncSchema）
func HandleHealth(ctx context.Context, req sdk.HealthRequest) (*sdk.HealthResponse, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.HealthResponse{OK: false, Message: err.Error()}, nil
	}
	user, err := client.VerifyAuth(ctx)
	if err != nil {
		return &sdk.HealthResponse{OK: false, Message: fmt.Sprintf("Jira 认证校验失败：%v", err)}, nil
	}
	syncSchema := DiscoverSyncSchema(ctx, client, req.Config)
	modeLabel := "Jira Cloud v3"
	if !client.IsCloudV3() {
		modeLabel = "Jira Server/DC v2"
	}
	msg := fmt.Sprintf("%s 连通正常（账号：%s，已发现 %d 类可映射实体、%d 个字段）",
		modeLabel,
		firstNonEmpty(user.DisplayName, user.Name, user.EmailAddress, "authenticated"),
		len(syncSchema.SourceTypes),
		len(syncSchema.Fields),
	)
	return &sdk.HealthResponse{
		OK:         true,
		PluginKey:  PluginKey,
		Version:    PluginVersion,
		Message:    msg,
		SyncSchema: syncSchema,
		Meta: map[string]any{
			"authMode":  client.AuthMode,
			"boardType": syncSchema.BoardType,
		},
	}, nil
}

// HandleResources 在实体详情抽屉提供实时搜索 Jira 工单或项目的能力（供实例级手动按需绑定）
func HandleResources(ctx context.Context, req sdk.ResourcesRequest) (*sdk.ResourcesResponse, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(req.Query)

	// 搜索 Jira 项目（如在项目实体抽屉绑定已有项目实例）
	if req.ResourceType == ResourceTypeProject {
		projects, pErr := client.ListProjects(ctx)
		if pErr != nil {
			return nil, pErr
		}
		items := make([]sdk.ResourceSearchItem, 0, len(projects))
		lowerQ := strings.ToLower(q)
		for _, p := range projects {
			if lowerQ != "" && !strings.Contains(strings.ToLower(p.Key+" "+p.Name), lowerQ) {
				continue
			}
			items = append(items, sdk.ResourceSearchItem{
				ExternalID: p.Key,
				Title:      fmt.Sprintf("%s · %s", p.Key, p.Name),
				Subtitle:   "Jira Project",
				URL:        client.BrowseURL(p.Key),
			})
		}
		return &sdk.ResourcesResponse{Items: items}, nil
	}

	// 默认搜索 Jira 工单
	var jql string
	if isLikelyIssueKey(strings.ToUpper(q)) {
		jql = fmt.Sprintf("key = %q", strings.ToUpper(q))
	} else if q != "" {
		jql = fmt.Sprintf("text ~ %q ORDER BY updated DESC", q)
	} else {
		jql = BuildSyncJQL(req.Config, parseProjectKeys(req.Config))
	}
	issues, err := client.SearchIssues(ctx, jql, 20)
	if err != nil {
		return nil, err
	}
	items := make([]sdk.ResourceSearchItem, 0, len(issues))
	for _, it := range issues {
		sub := fmt.Sprintf("%s · %s", it.IssueType, it.Status.Name)
		if it.SprintName != "" {
			sub += " · " + it.SprintName
		}
		items = append(items, sdk.ResourceSearchItem{
			ExternalID: it.Key,
			Title:      fmt.Sprintf("%s %s", it.Key, it.Summary),
			Subtitle:   sub,
			URL:        client.BrowseURL(it.Key),
			Meta: map[string]any{
				"issueType": it.IssueType,
				"status":    it.Status.Name,
			},
		})
	}
	return &sdk.ResourcesResponse{Items: items}, nil
}

// HandlePanel 构建实体详情抽屉的 L2 声明式富组件卡片（支持多关联工单、阻塞告警与子任务进度）
func HandlePanel(ctx context.Context, req sdk.PanelRequest) (*sdk.PanelCard, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.PanelCard{
			Headline: "Jira 协同",
			Warning:  err.Error(),
			Items:    []sdk.PanelItem{},
		}, nil
	}

	issueLinks := collectEntityLinks(req.Entity, ResourceTypeIssue)
	projLinks := collectEntityLinks(req.Entity, ResourceTypeProject)

	card := &sdk.PanelCard{
		Headline:                "Jira 工单协同",
		CanBindResource:         true,
		BindResourceType:        ResourceTypeIssue,
		BindResourceCardinality: "multiple",
		BindResourceHint:        "搜索并绑定一个或多个 Jira 工单（也可在项目实体上绑定 Jira Project 实现自动复用）",
		BoundResources:          issueLinks,
		Items:                   []sdk.PanelItem{},
	}
	if len(issueLinks) > 0 {
		lk := issueLinks[0]
		card.BoundResource = &lk
	} else if len(projLinks) > 0 {
		lk := projLinks[0]
		card.BoundResource = &lk
		card.Subtitle = fmt.Sprintf("已绑定 Jira 项目 %s", lk.ExternalID)
	}

	if len(issueLinks) == 0 {
		card.Subtitle = firstNonEmpty(card.Subtitle, "尚未绑定 Jira 工单，可搜索绑定或一键反向创建")
		card.Actions = []sdk.PanelAction{
			{
				ActionKey:   ActionCreateIssue,
				Label:       "同步创建到 Jira",
				Description: "基于当前实体标题与描述创建 Jira 工单并自动建立绑定",
				Tone:        "primary",
				DefaultParams: map[string]string{
					"projectKey": firstSliceItem(parseProjectKeys(req.Config)),
					"issueType":  "Story",
				},
			},
			{
				ActionKey:   ActionTriggerSyncNow,
				Label:       "立即同步一次",
				Description: "按当前映射规则立即拉取 Jira 项目/迭代/工单同步至看板",
				Tone:        "default",
			},
		}
		return card, nil
	}

	totalSubtasks, doneSubtasks := 0, 0
	var blockers []string
	var recentComments []string
	doneSet := parseStatusNameSet(req.Config.Get("doneStatusNames"))

	for _, lk := range issueLinks {
		issue, gErr := client.GetIssue(ctx, lk.ExternalID)
		if gErr != nil {
			card.Items = append(card.Items, sdk.PanelItem{
				Key:      lk.ExternalID,
				Kind:     "link",
				Title:    firstNonEmpty(lk.Title, lk.ExternalID),
				Subtitle: "实时拉取失败：" + gErr.Error(),
				URL:      firstNonEmpty(lk.URL, client.BrowseURL(lk.ExternalID)),
				StatusBadge: &sdk.PanelBadge{
					Label: "同步异常",
					Tone:  "warning",
				},
			})
			continue
		}

		tone := statusTone(issue.Status, doneSet)
		meta := []string{issue.IssueType}
		if issue.Priority != "" {
			meta = append(meta, "优先级: "+issue.Priority)
		}
		if issue.SprintName != "" {
			meta = append(meta, "迭代: "+issue.SprintName)
		}
		if issue.Assignee != "" {
			meta = append(meta, "经办人: "+issue.Assignee)
		}
		card.Items = append(card.Items, sdk.PanelItem{
			Key:         issue.Key,
			Kind:        "link",
			Title:       fmt.Sprintf("%s · %s", issue.Key, issue.Summary),
			Subtitle:    sdk.TruncateRunes(issue.DescMD, 120),
			URL:         client.BrowseURL(issue.Key),
			StatusBadge: &sdk.PanelBadge{Label: issue.Status.Name, Tone: tone},
			Meta:        meta,
		})

		for _, st := range issue.Subtasks {
			totalSubtasks++
			if isStatusDone(st.Fields.Status, doneSet) {
				doneSubtasks++
			}
		}
		for _, b := range findUnresolvedBlockers(*issue, doneSet) {
			blockers = append(blockers, b)
		}
		for i := len(issue.Comments) - 1; i >= 0 && len(recentComments) < 3; i-- {
			c := issue.Comments[i]
			body := strings.TrimSpace(strings.ReplaceAll(ADFToMarkdown(c.Body), nwSyncCommentMarker, ""))
			if body == "" {
				continue
			}
			recentComments = append(recentComments, fmt.Sprintf("- **%s**（%s）：%s",
				firstNonEmpty(c.Author.DisplayName, c.Author.Name, "Jira 用户"),
				issue.Key,
				sdk.TruncateRunes(body, 140),
			))
		}
	}

	// L2 声明式指标卡与阻塞告警 Callout
	card.Blocks = append(card.Blocks, sdk.PanelUIBlock{
		Type: "metrics",
		Metrics: []sdk.PanelMetricItem{
			{Label: "关联 Jira 工单", Value: fmt.Sprintf("%d", len(issueLinks)), Tone: "info"},
			{Label: "阻塞依赖", Value: fmt.Sprintf("%d", len(blockers)), Tone: ternary(len(blockers) > 0, "danger", "success")},
			{Label: "子任务进度", Value: fmt.Sprintf("%d / %d", doneSubtasks, totalSubtasks), Tone: ternary(totalSubtasks > 0 && doneSubtasks < totalSubtasks, "warning", "default")},
		},
	})
	if len(blockers) > 0 {
		card.Blocks = append(card.Blocks, sdk.PanelUIBlock{
			Type:     "callout",
			Title:    "存在未关闭的 Jira 阻塞依赖",
			Tone:     "danger",
			Markdown: strings.Join(blockers, "\n"),
		})
	}
	if len(recentComments) > 0 {
		card.Blocks = append(card.Blocks, sdk.PanelUIBlock{
			Type:     "markdown",
			Title:    "最新 Jira 业务讨论（已脱敏）",
			Markdown: strings.Join(recentComments, "\n"),
		})
	}

	firstKey := issueLinks[0].ExternalID
	card.Subtitle = fmt.Sprintf("已关联 %d 条 Jira 工单 · 主单 %s", len(issueLinks), firstKey)
	card.Actions = []sdk.PanelAction{
		{
			ActionKey:   ActionRefreshSync,
			Label:       "刷新同步",
			Description: "重新拉取关联 Jira 工单最新状态与字段",
			Tone:        "default",
		},
		{
			ActionKey:     ActionAddComment,
			Label:         "写 Jira 评论",
			DefaultParams: map[string]string{"issueKey": firstKey},
		},
		{
			ActionKey:     ActionTransition,
			Label:         "推进 / 关单",
			Tone:          "danger",
			ConfirmText:   "确认将目标 Jira 工单状态流转至指定目标状态？",
			DefaultParams: map[string]string{"issueKey": firstKey},
		},
	}
	return card, nil
}

// HandleAction 处理受控外部协同动作（刷新、评论、反向建单、人工流转/关单、试跑检测）
func HandleAction(ctx context.Context, req sdk.ActionRequest) (*sdk.ActionResult, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return nil, err
	}
	switch req.ActionKey {
	case ActionRefreshSync:
		links := collectEntityLinks(req.Entity, ResourceTypeIssue)
		if len(links) == 0 {
			return &sdk.ActionResult{OK: false, Message: "当前实体尚未绑定 Jira 工单"}, nil
		}
		upserts := make([]sdk.ExternalLinkUpsert, 0, len(links))
		attrUpdates := map[string]string{}
		for i, lk := range links {
			issue, gErr := client.GetIssue(ctx, lk.ExternalID)
			if gErr != nil {
				return nil, gErr
			}
			upserts = append(upserts, sdk.ExternalLinkUpsert{
				ResourceType: ResourceTypeIssue,
				ExternalID:   issue.Key,
				Title:        fmt.Sprintf("%s %s", issue.Key, issue.Summary),
				URL:          client.BrowseURL(issue.Key),
				Status:       issue.Status.Name,
				Meta: map[string]any{
					"statusCategory": issue.Status.StatusCategory.Key,
					"sprintName":     issue.SprintName,
				},
			})
			if i == 0 {
				attrUpdates["Jira 状态"] = issue.Status.Name
				if issue.Assignee != "" {
					attrUpdates["Jira 经办人"] = issue.Assignee
				}
			}
		}
		return &sdk.ActionResult{
			OK:               true,
			Message:          fmt.Sprintf("已刷新 %d 条关联 Jira 工单状态", len(upserts)),
			AttributeUpdates: attrUpdates,
			UpsertLinks:      upserts,
		}, nil

	case ActionAddComment:
		issueKey := resolveTargetIssueKey(req.Entity, req.Params["issueKey"])
		comment := strings.TrimSpace(req.Params["comment"])
		if issueKey == "" || comment == "" {
			return nil, fmt.Errorf("缺少 issueKey 或评论内容")
		}
		finalComment := fmt.Sprintf("[NexusWork %s] %s\n\n%s", req.Entity.EntityCode, comment, nwSyncCommentMarker)
		if err := client.AddComment(ctx, issueKey, finalComment); err != nil {
			return nil, err
		}
		return &sdk.ActionResult{
			OK:          true,
			Message:     fmt.Sprintf("已向 Jira %s 追加进展评论", issueKey),
			ExternalURL: client.BrowseURL(issueKey),
		}, nil

	case ActionCreateIssue:
		projectKey := strings.TrimSpace(req.Params["projectKey"])
		if projectKey == "" {
			projectKey = firstSliceItem(parseProjectKeys(req.Config))
		}
		issueType := firstNonEmpty(req.Params["issueType"], "Story")
		if projectKey == "" {
			return nil, fmt.Errorf("请指定目标 Jira 项目 Key")
		}
		desc := req.Entity.Description
		if desc == "" {
			desc = fmt.Sprintf("由 NexusWork 实体 %s 创建", req.Entity.EntityCode)
		}
		createdKey, err := client.CreateIssue(ctx, projectKey, issueType, req.Entity.Title, desc)
		if err != nil {
			return nil, err
		}
		return &sdk.ActionResult{
			OK:          true,
			Message:     fmt.Sprintf("已创建 Jira 工单 %s 并自动绑定", createdKey),
			ExternalURL: client.BrowseURL(createdKey),
			UpsertLinks: []sdk.ExternalLinkUpsert{
				{
					ResourceType: ResourceTypeIssue,
					ExternalID:   createdKey,
					Title:        fmt.Sprintf("%s %s", createdKey, req.Entity.Title),
					URL:          client.BrowseURL(createdKey),
					Status:       "To Do",
				},
			},
		}, nil

	case ActionTransition:
		issueKey := resolveTargetIssueKey(req.Entity, req.Params["issueKey"])
		targetStatus := strings.TrimSpace(req.Params["targetStatus"])
		if issueKey == "" || targetStatus == "" {
			return nil, fmt.Errorf("缺少 issueKey 或目标状态名")
		}
		tr, err := findTransitionByStatusName(ctx, client, issueKey, targetStatus)
		if err != nil {
			return nil, err
		}
		if err := client.TransitionIssue(ctx, issueKey, tr.ID); err != nil {
			return nil, err
		}
		if note := strings.TrimSpace(req.Params["comment"]); note != "" {
			_ = client.AddComment(ctx, issueKey, fmt.Sprintf("[NexusWork %s] 状态已流转至 %s：%s\n\n%s",
				req.Entity.EntityCode, tr.To.Name, note, nwSyncCommentMarker))
		}
		return &sdk.ActionResult{
			OK:          true,
			Message:     fmt.Sprintf("已将 Jira %s 状态推进至「%s」", issueKey, tr.To.Name),
			ExternalURL: client.BrowseURL(issueKey),
			UpsertLinks: []sdk.ExternalLinkUpsert{
				{
					ResourceType: ResourceTypeIssue,
					ExternalID:   issueKey,
					Title:        issueKey,
					URL:          client.BrowseURL(issueKey),
					Status:       tr.To.Name,
				},
			},
		}, nil

	case ActionTriggerSyncNow:
		plan, err := BuildIncrementalSyncPlan(ctx, client, req.Config)
		if err != nil {
			return nil, err
		}
		return &sdk.ActionResult{
			OK: true,
			Message: fmt.Sprintf("已拉取 Jira 同步载荷 %d 条（项目 %d、迭代 %d、版本 %d、工单 %d，忽略 %d 条）",
				len(plan.Upserts), plan.ProjectCount, plan.SprintCount, plan.VersionCount, plan.IssueCount, plan.IgnoredCount),
			EntityUpserts: plan.Upserts,
		}, nil

	case ActionDryRunSync:
		plan, err := BuildIncrementalSyncPlan(ctx, client, req.Config)
		if err != nil {
			return nil, err
		}
		return &sdk.ActionResult{
			OK: true,
			Message: fmt.Sprintf("试跑检测完成：预计同步 %d 个实体（项目 %d、迭代 %d、版本 %d、工单 %d），忽略 %d 条未映射工单。",
				len(plan.Upserts), plan.ProjectCount, plan.SprintCount, plan.VersionCount, plan.IssueCount, plan.IgnoredCount),
			Data: map[string]any{
				"total":   len(plan.Upserts),
				"ignored": plan.IgnoredCount,
			},
		}, nil

	default:
		return nil, fmt.Errorf("不支持的 Jira 插件动作：%s", req.ActionKey)
	}
}

// HandleGuard 实现 4 条不死锁工作流流转硬门禁
func HandleGuard(ctx context.Context, req sdk.GuardRequest) (*sdk.GuardCheckResult, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.GuardCheckResult{Passed: false, Message: err.Error()}, nil
	}
	links := collectEntityLinks(req.Entity, ResourceTypeIssue)
	if len(links) == 0 {
		return &sdk.GuardCheckResult{Passed: true, Message: "当前实体未绑定 Jira 工单，默认放行"}, nil
	}

	doneSet := parseStatusNameSet(req.Config.Get("doneStatusNames"))
	readySet := parseStatusNameSet(firstNonEmpty(req.Params["readyStatuses"], req.Config.Get("readyStatusNames"), "QA Passed,Ready for Release,Approved,已验收,待发布,Done"))

	switch req.CapabilityKey {
	case GuardNoUnresolvedBlockers:
		var unresolved []string
		for _, lk := range links {
			issue, gErr := client.GetIssue(ctx, lk.ExternalID)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("查询 Jira %s 失败：%v", lk.ExternalID, gErr)}, nil
			}
			unresolved = append(unresolved, findUnresolvedBlockers(*issue, doneSet)...)
		}
		if len(unresolved) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: fmt.Sprintf("存在 %d 个未关闭的 Jira 阻塞单：%s", len(unresolved), strings.Join(unresolved, "；")),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: fmt.Sprintf("已核验 %d 条关联 Jira 工单均无未关闭阻塞依赖", len(links))}, nil

	case GuardSubtasksCompleted:
		var pending []string
		for _, lk := range links {
			issue, gErr := client.GetIssue(ctx, lk.ExternalID)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("查询 Jira %s 失败：%v", lk.ExternalID, gErr)}, nil
			}
			for _, st := range issue.Subtasks {
				if !isStatusDone(st.Fields.Status, doneSet) {
					pending = append(pending, fmt.Sprintf("%s(%s)", st.Key, st.Fields.Status.Name))
				}
			}
		}
		if len(pending) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: fmt.Sprintf("尚有 %d 个 Jira 子任务未完成：%s", len(pending), strings.Join(pending, "、")),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: "关联 Jira 工单的所有子任务均已完成"}, nil

	case GuardLinkedIssuesReady:
		var notReady []string
		for _, lk := range links {
			issue, gErr := client.GetIssue(ctx, lk.ExternalID)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("查询 Jira %s 失败：%v", lk.ExternalID, gErr)}, nil
			}
			if !isStatusDone(issue.Status, doneSet) && !matchesStatusSet(issue.Status.Name, readySet) {
				notReady = append(notReady, fmt.Sprintf("%s(%s)", issue.Key, issue.Status.Name))
			}
		}
		if len(notReady) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: fmt.Sprintf("关联 Jira 工单尚未进入可上线就绪态：%s", strings.Join(notReady, "、")),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: fmt.Sprintf("全部 %d 条关联 Jira 工单均已达可上线就绪态", len(links))}, nil

	case GuardAllLinkedIssuesDone:
		var notDone []string
		for _, lk := range links {
			issue, gErr := client.GetIssue(ctx, lk.ExternalID)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("查询 Jira %s 失败：%v", lk.ExternalID, gErr)}, nil
			}
			if !isStatusDone(issue.Status, doneSet) {
				notDone = append(notDone, fmt.Sprintf("%s(%s)", issue.Key, issue.Status.Name))
			}
		}
		if len(notDone) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: fmt.Sprintf("尚有 %d 条关联 Jira 工单未关闭：%s", len(notDone), strings.Join(notDone, "、")),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: fmt.Sprintf("全部 %d 条关联 Jira 工单已关闭", len(links))}, nil

	default:
		return &sdk.GuardCheckResult{Passed: false, Message: "不支持的 Jira 门禁：" + req.CapabilityKey}, nil
	}
}

// HandlePromptContext 为 AI 智能体自动注入经 ADF 清洗与密钥脱敏的 Jira 验收标准、阻塞链、子任务与最新讨论
func HandlePromptContext(ctx context.Context, req sdk.PromptContextRequest) (*sdk.PromptContextResponse, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.PromptContextResponse{Snippets: []sdk.PromptContextSnippet{}}, nil
	}
	links := collectEntityLinks(req.Entity, ResourceTypeIssue)
	if len(links) == 0 {
		return &sdk.PromptContextResponse{Snippets: []sdk.PromptContextSnippet{}}, nil
	}

	doneSet := parseStatusNameSet(req.Config.Get("doneStatusNames"))
	var sb strings.Builder
	for _, lk := range links {
		issue, gErr := client.GetIssue(ctx, lk.ExternalID)
		if gErr != nil {
			continue
		}
		sb.WriteString(fmt.Sprintf("### Jira %s · %s\n", issue.Key, issue.Summary))
		sb.WriteString(fmt.Sprintf("- 类型：%s | 状态：%s | 优先级：%s | 迭代：%s | 经办人：%s\n",
			issue.IssueType, issue.Status.Name, firstNonEmpty(issue.Priority, "-"),
			firstNonEmpty(issue.SprintName, "-"), firstNonEmpty(issue.Assignee, "-")))
		if issue.DescMD != "" {
			sb.WriteString("\n**验收标准与描述**：\n" + sdk.TruncateRunes(issue.DescMD, 1200) + "\n")
		}
		if blockers := findUnresolvedBlockers(*issue, doneSet); len(blockers) > 0 {
			sb.WriteString("\n**⚠️ 未解决阻塞依赖**：\n" + strings.Join(blockers, "\n") + "\n")
		}
		if len(issue.Subtasks) > 0 {
			sb.WriteString("\n**子任务清单**：\n")
			for _, st := range issue.Subtasks {
				mark := " "
				if isStatusDone(st.Fields.Status, doneSet) {
					mark = "x"
				}
				sb.WriteString(fmt.Sprintf("- [%s] %s %s (%s)\n", mark, st.Key, st.Fields.Summary, st.Fields.Status.Name))
			}
		}
		if len(issue.Comments) > 0 {
			start := len(issue.Comments) - 3
			if start < 0 {
				start = 0
			}
			sb.WriteString("\n**最新业务评论**：\n")
			for _, c := range issue.Comments[start:] {
				body := strings.TrimSpace(strings.ReplaceAll(ADFToMarkdown(c.Body), nwSyncCommentMarker, ""))
				if body == "" {
					continue
				}
				sb.WriteString(fmt.Sprintf("- %s：%s\n", firstNonEmpty(c.Author.DisplayName, c.Author.Name, "用户"), sdk.TruncateRunes(body, 280)))
			}
		}
		sb.WriteString("\n")
	}

	content := strings.TrimSpace(sb.String())
	if content == "" {
		return &sdk.PromptContextResponse{Snippets: []sdk.PromptContextSnippet{}}, nil
	}
	return &sdk.PromptContextResponse{
		Snippets: []sdk.PromptContextSnippet{
			{
				Title:    "Jira 关联需求与业务讨论（实时）",
				Content:  content,
				Priority: 80,
			},
		},
	}, nil
}

// HandleMCPTool 处理 5 个分权 MCP 工具（3 只读 + 2 受控写，终态 Done 永久硬红线拦截）
func HandleMCPTool(ctx context.Context, req sdk.MCPToolRequest) (*sdk.MCPToolResult, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
	}

	strArg := func(key string) string {
		if req.Args == nil {
			return ""
		}
		s, _ := req.Args[key].(string)
		return strings.TrimSpace(s)
	}

	switch req.ToolName {
	case "search_issues":
		jql := strArg("jql")
		if jql == "" {
			q := strArg("query")
			if q == "" {
				jql = BuildSyncJQL(req.Config, parseProjectKeys(req.Config))
			} else if isLikelyIssueKey(strings.ToUpper(q)) {
				jql = fmt.Sprintf("key = %q", strings.ToUpper(q))
			} else {
				jql = fmt.Sprintf("text ~ %q ORDER BY updated DESC", q)
			}
		}
		maxResults := 15
		if rawMax, ok := req.Args["maxResults"].(float64); ok && rawMax > 0 && rawMax <= 30 {
			maxResults = int(rawMax)
		}
		issues, sErr := client.SearchIssues(ctx, jql, maxResults)
		if sErr != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: sErr.Error()}, nil
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("共检索到 %d 条 Jira 工单：\n", len(issues)))
		for _, it := range issues {
			sb.WriteString(fmt.Sprintf("- **%s** [%s | %s | %s] %s (%s)\n",
				it.Key, it.IssueType, it.Status.Name, firstNonEmpty(it.Priority, "-"), it.Summary, client.BrowseURL(it.Key)))
		}
		return &sdk.MCPToolResult{OK: true, Text: sb.String()}, nil

	case "get_issue":
		key := strArg("issueKey")
		if key == "" {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少必填参数 issueKey"}, nil
		}
		issue, gErr := client.GetIssue(ctx, key)
		if gErr != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: gErr.Error()}, nil
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("# %s · %s\n- 类型：%s | 状态：%s | 优先级：%s | 迭代：%s\n- 链接：%s\n",
			issue.Key, issue.Summary, issue.IssueType, issue.Status.Name, firstNonEmpty(issue.Priority, "-"),
			firstNonEmpty(issue.SprintName, "-"), client.BrowseURL(issue.Key)))
		if issue.DescMD != "" {
			sb.WriteString("\n## 描述与验收标准\n" + issue.DescMD + "\n")
		}
		return &sdk.MCPToolResult{OK: true, Text: sb.String()}, nil

	case "list_transitions":
		key := strArg("issueKey")
		if key == "" {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少必填参数 issueKey"}, nil
		}
		trs, lErr := client.ListTransitions(ctx, key)
		if lErr != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: lErr.Error()}, nil
		}
		doneSet := parseStatusNameSet(req.Config.Get("doneStatusNames"))
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("%s 可用状态流转（共 %d 个）：\n", key, len(trs)))
		for _, tr := range trs {
			tag := "非终态"
			if isStatusDone(tr.To, doneSet) {
				tag = "终态（仅限人工关闭，AI 禁止直接流转）"
			}
			sb.WriteString(fmt.Sprintf("- %s → **%s** [%s]\n", tr.Name, tr.To.Name, tag))
		}
		return &sdk.MCPToolResult{OK: true, Text: sb.String()}, nil

	case "add_comment":
		if !req.Config.GetBool("allowAgentComment") {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "当前插件实例未开启 allowAgentComment，已拒绝 AI 写入 Jira 评论"}, nil
		}
		key, body := strArg("issueKey"), strArg("comment")
		if key == "" || body == "" {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少 issueKey 或 comment"}, nil
		}
		finalBody := fmt.Sprintf("[NexusWork AI] %s\n\n%s", body, nwSyncCommentMarker)
		if err := client.AddComment(ctx, key, finalBody); err != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
		}
		return &sdk.MCPToolResult{OK: true, Text: fmt.Sprintf("已以 [NexusWork AI] 署名向 %s 写入进展评论。", key)}, nil

	case "transition_issue":
		if !req.Config.GetBool("allowAgentTransition") {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "当前插件实例未开启 allowAgentTransition，已拒绝 AI 推进 Jira 状态"}, nil
		}
		key, targetStatus := strArg("issueKey"), strArg("targetStatus")
		if key == "" || targetStatus == "" {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少 issueKey 或 targetStatus"}, nil
		}
		tr, fErr := findTransitionByStatusName(ctx, client, key, targetStatus)
		if fErr != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: fErr.Error()}, nil
		}
		// 安全硬红线：永久禁止 AI 通过 MCP 直接关闭至 Done 终态
		doneSet := parseStatusNameSet(req.Config.Get("doneStatusNames"))
		if isStatusDone(tr.To, doneSet) {
			return &sdk.MCPToolResult{
				OK:      false,
				IsError: true,
				Error:   fmt.Sprintf("安全硬红线拦截：目标状态「%s」属于终态（Done），永久禁止 AI 智能体直接关闭 Jira 工单，请交由人工验收关单", tr.To.Name),
			}, nil
		}
		if err := client.TransitionIssue(ctx, key, tr.ID); err != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
		}
		if note := strArg("comment"); note != "" {
			_ = client.AddComment(ctx, key, fmt.Sprintf("[NexusWork AI] 状态推进至 %s：%s\n\n%s", tr.To.Name, note, nwSyncCommentMarker))
		}
		return &sdk.MCPToolResult{OK: true, Text: fmt.Sprintf("已将 Jira %s 推进至非终态「%s」。", key, tr.To.Name)}, nil

	default:
		return &sdk.MCPToolResult{OK: false, IsError: true, Error: "未知 MCP 工具：" + req.ToolName}, nil
	}
}

// HandleEntityHook 在 NexusWork 节点流转后自动按 nodeTransitionMapping 推进非终态并写入防回环摘要评论
func HandleEntityHook(ctx context.Context, req sdk.EntityHookRequest) (*sdk.EntityHookResult, error) {
	if req.Hook != "after_transition" {
		return &sdk.EntityHookResult{}, nil
	}
	mapping := parseNodeTransitionMapping(req.Config.Get("nodeTransitionMapping"))
	targetStatus, ok := mapping[strings.TrimSpace(req.Input.ToNodeID)]
	if !ok || targetStatus == "" {
		return &sdk.EntityHookResult{}, nil
	}
	jiraKey := strings.TrimSpace(req.Input.Attributes["Jira 工单"])
	if jiraKey == "" {
		return &sdk.EntityHookResult{}, nil
	}
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.EntityHookResult{}, nil
	}
	doneSet := parseStatusNameSet(req.Config.Get("doneStatusNames"))
	if tr, fErr := findTransitionByStatusName(ctx, client, jiraKey, targetStatus); fErr == nil && !isStatusDone(tr.To, doneSet) {
		_ = client.TransitionIssue(ctx, jiraKey, tr.ID)
	}
	summary := fmt.Sprintf("[NexusWork %s] 已流转至「%s」（操作人：%s）",
		req.Input.EntityCode,
		firstNonEmpty(req.Input.ToNodeName, req.Input.ToNodeID),
		firstNonEmpty(req.Input.ActorName, "系统"),
	)
	if strings.TrimSpace(req.Input.Note) != "" {
		summary += "\n说明：" + strings.TrimSpace(req.Input.Note)
	}
	_ = client.AddComment(ctx, jiraKey, summary+"\n\n"+nwSyncCommentMarker)
	return &sdk.EntityHookResult{}, nil
}

// HandleScheduledJob 执行 15 分钟兜底增量镜像同步（关闭自动同步时静默跳过）
func HandleScheduledJob(ctx context.Context, req sdk.ScheduledJobRequest) (*sdk.ScheduledJobResult, error) {
	if !req.Config.GetBool("autoSyncEnabled") {
		return &sdk.ScheduledJobResult{OK: true, Summary: "自动同步未开启，跳过本次巡检"}, nil
	}
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.ScheduledJobResult{OK: false, Error: err.Error()}, nil
	}
	plan, err := BuildIncrementalSyncPlan(ctx, client, req.Config)
	if err != nil {
		return &sdk.ScheduledJobResult{OK: false, Error: err.Error()}, nil
	}
	return &sdk.ScheduledJobResult{
		OK:            true,
		Summary:       fmt.Sprintf("拉取 Jira 同步载荷 %d 条（忽略未映射 %d 条）", len(plan.Upserts), plan.IgnoredCount),
		EntityUpserts: plan.Upserts,
	}, nil
}

// HandleWebhook 处理 Jira 实时推送 Webhook，内置密钥校验、防回环识别与声明式 entityUpserts 返回
func HandleWebhook(ctx context.Context, req sdk.WebhookRequest) (*sdk.WebhookResult, error) {
	if sec := req.Config.Get("webhookSecret"); sec != "" {
		if !verifyJiraWebhookSecret(sec, req.Headers, []byte(req.Body)) {
			return nil, fmt.Errorf("Jira Webhook 签名或密钥校验失败")
		}
	}

	var payload struct {
		WebhookEvent string         `json:"webhookEvent"`
		Issue        map[string]any `json:"issue"`
		Comment      struct {
			Body any `json:"body"`
		} `json:"comment"`
	}
	if err := json.Unmarshal([]byte(req.Body), &payload); err != nil {
		return &sdk.WebhookResult{Accepted: false, Summary: "无法解析 Jira Webhook JSON"}, nil
	}

	// 防回环：检测 NexusWork 自身回写的带 <!-- nw-sync --> 标记的评论事件
	if strings.Contains(ADFToMarkdown(payload.Comment.Body), nwSyncCommentMarker) {
		return &sdk.WebhookResult{
			Accepted:  true,
			EventType: "echo_ignored",
			Summary:   "检测到 NexusWork 自身回写防回环标记，已自动忽略",
		}, nil
	}

	if payload.Issue == nil {
		return &sdk.WebhookResult{Accepted: true, EventType: firstNonEmpty(payload.WebhookEvent, "jira_event"), Summary: "非工单事件已忽略"}, nil
	}

	issue := ParseIssueNormalized(payload.Issue)
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.WebhookResult{Accepted: true, EventType: payload.WebhookEvent, Summary: "实例配置不完整，跳过处理"}, nil
	}

	res := &sdk.WebhookResult{
		Accepted:     true,
		EventType:    firstNonEmpty(payload.WebhookEvent, "jira_issue_updated"),
		Summary:      fmt.Sprintf("收到 Jira %s (%s) 变更事件", issue.Key, issue.Status.Name),
		ExternalID:   issue.Key,
		ResourceType: ResourceTypeIssue,
		Status:       issue.Status.Name,
		URL:          client.BrowseURL(issue.Key),
	}

	// 开启自动同步时，实时将该变更工单转为 entityUpserts
	if req.Config.GetBool("autoSyncEnabled") {
		mapping := sdk.ParseEntityMappingConfig(req.Config.Get("entityMapping"))
		if upsert, ok := BuildIssueUpsert(
			client, issue, mapping,
			extractEntityTypeKey(mapping.TypeMap[SourceTypeProject]),
			extractEntityTypeKey(mapping.TypeMap[SourceTypeSprint]),
			extractEntityTypeKey(mapping.TypeMap[SourceTypeVersion]),
			mapping.TypeMap[SourceTypeSprint],
			mapping.TypeMap[SourceTypeVersion],
		); ok {
			res.EntityUpserts = []sdk.EntityUpsertSpec{upsert}
		}
	}
	return res, nil
}

// ==================== 内部辅助函数 ====================

func collectEntityLinks(ent sdk.EntityContext, resourceType string) []sdk.ExternalLinkSnapshot {
	out := make([]sdk.ExternalLinkSnapshot, 0)
	seen := map[string]struct{}{}
	for _, lk := range ent.DirectLinks {
		if lk.ResourceType == resourceType {
			if _, ok := seen[lk.ExternalID]; !ok {
				seen[lk.ExternalID] = struct{}{}
				out = append(out, lk)
			}
		}
	}
	return out
}

func resolveTargetIssueKey(ent sdk.EntityContext, paramKey string) string {
	if k := strings.TrimSpace(paramKey); k != "" {
		return k
	}
	links := collectEntityLinks(ent, ResourceTypeIssue)
	if len(links) > 0 {
		return links[0].ExternalID
	}
	return ""
}

func parseStatusNameSet(raw string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			set[p] = struct{}{}
		}
	}
	return set
}

func matchesStatusSet(statusName string, set map[string]struct{}) bool {
	_, ok := set[strings.ToLower(strings.TrimSpace(statusName))]
	return ok
}

func isStatusDone(st Status, extraDone map[string]struct{}) bool {
	if strings.EqualFold(st.StatusCategory.Key, "done") {
		return true
	}
	return matchesStatusSet(st.Name, extraDone)
}

func statusTone(st Status, extraDone map[string]struct{}) string {
	if isStatusDone(st, extraDone) {
		return "success"
	}
	if strings.EqualFold(st.StatusCategory.Key, "indeterminate") {
		return "info"
	}
	return "neutral"
}

func findUnresolvedBlockers(issue Issue, doneSet map[string]struct{}) []string {
	var out []string
	for _, link := range issue.IssueLinks {
		inwardDesc := strings.ToLower(link.Type.Inward)
		if link.InwardIssue != nil && (strings.Contains(inwardDesc, "blocked by") || strings.Contains(inwardDesc, "阻塞")) {
			if !isStatusDone(link.InwardIssue.Fields.Status, doneSet) {
				out = append(out, fmt.Sprintf("- **%s** %s（当前状态：%s）",
					link.InwardIssue.Key, link.InwardIssue.Fields.Summary, link.InwardIssue.Fields.Status.Name))
			}
		}
	}
	return out
}

func findTransitionByStatusName(ctx context.Context, client *Client, issueKey, targetStatus string) (*Transition, error) {
	trs, err := client.ListTransitions(ctx, issueKey)
	if err != nil {
		return nil, err
	}
	want := strings.ToLower(strings.TrimSpace(targetStatus))
	for i := range trs {
		if strings.ToLower(strings.TrimSpace(trs[i].To.Name)) == want || strings.ToLower(strings.TrimSpace(trs[i].Name)) == want {
			return &trs[i], nil
		}
	}
	avail := make([]string, 0, len(trs))
	for _, tr := range trs {
		avail = append(avail, tr.To.Name)
	}
	return nil, fmt.Errorf("工单 %s 无法流转至「%s」（当前可用状态：%s）", issueKey, targetStatus, strings.Join(avail, " / "))
}

func parseNodeTransitionMapping(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			k, v := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			if k != "" && v != "" {
				out[k] = v
			}
		}
	}
	return out
}

func verifyJiraWebhookSecret(secret string, headers map[string]string, body []byte) bool {
	getHeader := func(name string) string {
		for k, v := range headers {
			if strings.EqualFold(k, name) {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if raw := getHeader("X-Webhook-Secret"); raw != "" && hmac.Equal([]byte(raw), []byte(secret)) {
		return true
	}
	if sig := getHeader("X-Hub-Signature-256"); sig != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if hmac.Equal([]byte(sig), []byte(expected)) {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstSliceItem(list []string) string {
	if len(list) > 0 {
		return list[0]
	}
	return ""
}

func ternary(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}
