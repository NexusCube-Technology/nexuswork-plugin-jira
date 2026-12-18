package jira

import sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"

const (
	PluginKey     = "jira_sync"
	PluginVersion = "1.0.1"

	ResourceTypeIssue   = "jira_issue"
	ResourceTypeProject = "jira_project"
	ResourceTypeSprint  = "jira_sprint"
	ResourceTypeVersion = "jira_version"

	GuardNoUnresolvedBlockers = "jira.no_unresolved_blockers"
	GuardSubtasksCompleted    = "jira.subtasks_completed"
	GuardLinkedIssuesReady    = "jira.linked_issues_ready"
	GuardAllLinkedIssuesDone  = "jira.all_linked_issues_done"

	ActionRefreshSync    = "refresh_sync"
	ActionTriggerSyncNow = "trigger_sync_now"
	ActionAddComment     = "add_comment"
	ActionTransition     = "transition_issue"
	ActionCreateIssue    = "create_issue"
	ActionDryRunSync     = "dry_run_sync"

	JobIncrementalSync = "jira_incremental_sync"

	// nwSyncCommentMarker 写回 Jira 评论时附带的隐藏防回环标记
	nwSyncCommentMarker = "<!-- nw-sync -->"
)

// Manifest 返回生产级 Jira 协同插件自描述清单（Protocol v1.1）
func Manifest() sdk.Manifest {
	return sdk.Manifest{
		Key:           PluginKey,
		DisplayName:   "Jira 协同与无感同步",
		Category:      "registry",
		CategoryLabel: "项目管理与协同",
		Description:   "同时兼容 Jira Cloud (REST v3 + ADF) 与 Jira Server/Data Center (REST v2 + PAT)，支持双边全动态实体类型映射（含 Project / Sprint 迭代 / Fix Version / 工单）、多上级自动挂载、不死锁上线门禁、AI 上下文注入与分权 MCP 工具。",
		Author:        "NexusCube Technology",
		Version:       PluginVersion,
		HomepageURL:   "https://github.com/NexusCube-Technology/nexuswork-plugin-jira",
		Tags:          []string{"jira", "agile", "sprint", "sync", "guard", "mcp", "official"},
		Runtime: &sdk.RuntimeSpec{
			Type:        "container",
			Image:       "ghcr.io/nexuscube-technology/nexuswork-plugin-jira:" + PluginVersion,
			Port:        8080,
			HealthPath:  "/health",
			CPULimit:    "200m",
			MemoryLimit: "256Mi",
		},
		// 严格遵循极简产品定稿：零多余左侧扩展视图（不注册 workspace_page），事项直接融入原生看板
		Traits: []string{
			"entity_panel",
			"action",
			"guard",
			"prompt_context",
			"mcp_tool",
			"webhook",
			"entity_hook",
			"scheduled_job",
		},
		ConfigSchema: []sdk.ConfigFieldSpec{
			{
				Key:         "jiraBaseUrl",
				Label:       "Jira 站点地址",
				Type:        "url",
				Required:    true,
				Placeholder: "https://your-org.atlassian.net 或 https://jira.internal.company.com",
				HelpText:    "Jira Cloud 或自建 Server / Data Center 根地址（末尾无需斜杠）",
			},
			{
				Key:          "authMode",
				Label:        "部署形态与鉴权模式",
				Type:         "select",
				Required:     true,
				DefaultValue: "cloud_basic",
				Options: []sdk.ConfigFieldOption{
					{Value: "cloud_basic", Label: "Jira Cloud (REST v3 + 邮箱/API Token)"},
					{Value: "pat_bearer", Label: "Jira Server / Data Center (REST v2 + PAT Bearer)"},
					{Value: "server_basic", Label: "Jira Server / Data Center (REST v2 + 用户名/密码)"},
				},
				HelpText: "自动匹配对应 REST API 版本、ADF/Markdown 转换器与鉴权头格式",
			},
			{
				Key:         "apiToken",
				Label:       "API Token / PAT / 密码",
				Type:        "password",
				Required:    true,
				Secret:      true,
				Placeholder: "输入 Jira API Token 或 Personal Access Token",
				HelpText:    "AES-256-GCM 加密存储，绝不明文回显",
			},
			{
				Key:         "username",
				Label:       "账号邮箱 / 用户名",
				Type:        "text",
				Placeholder: "you@company.com（PAT 模式可留空）",
				HelpText:    "Jira Cloud 填 Atlassian 账号邮箱，Server Basic 填登录用户名，PAT Bearer 模式可留空",
			},
			{
				Key:          "autoSyncEnabled",
				Label:        "开启自动同步到当前空间",
				Type:         "boolean",
				DefaultValue: "false",
				HelpText:     "默认关闭（仅在事项抽屉按需搜索绑定）；开启后按下方范围与实体类型映射自动同步到原生看板",
			},
			{
				Key:         "projectKeys",
				Label:       "同步的 Jira 项目 Key",
				Type:        "text",
				Placeholder: "ENG,PAY（多个用英文逗号分隔，留空则拉取首个可见项目）",
				HelpText:    "限定自动同步与元数据发现覆盖的 Jira 项目范围，避免拉入全公司无关项目",
			},
			{
				Key:          "syncScope",
				Label:        "自动同步范围过滤",
				Type:         "select",
				DefaultValue: "active_and_future_sprints",
				Options: []sdk.ConfigFieldOption{
					{Value: "active_and_future_sprints", Label: "活跃与规划中迭代（Scrum 推荐）"},
					{Value: "active_sprint", Label: "仅当前活跃迭代"},
					{Value: "label_opt_in", Label: "仅带指定托管标签的工单"},
					{Value: "all_open", Label: "项目内全部未关闭工单（Kanban 推荐）"},
					{Value: "custom_jql", Label: "自定义 JQL 过滤（高级）"},
				},
			},
			{
				Key:      "entityMapping",
				Label:    "实体类型与字段映射",
				Type:     "entity_mapping",
				HelpText: "双边 100% 动态发现：先保存并点「测试」拉取 Jira 项目/迭代/工单类型与自定义字段，再按需下拉映射到当前空间实体",
			},
			{
				Key:          "syncLabel",
				Label:        "托管标签名（按标签同步时生效）",
				Type:         "text",
				Advanced:     true,
				DefaultValue: "nexuswork",
				Placeholder:  "nexuswork",
			},
			{
				Key:         "customJql",
				Label:       "自定义同步 JQL（custom_jql 模式生效）",
				Type:        "textarea",
				Advanced:    true,
				Placeholder: "project in (ENG) AND statusCategory != Done ORDER BY updated DESC",
			},
			{
				Key:          "readyStatusNames",
				Label:        "上线前就绪状态名（用于 linked_issues_ready 门禁）",
				Type:         "text",
				Advanced:     true,
				DefaultValue: "QA Passed,Ready for Release,Approved,已验收,待发布,Done",
				HelpText:     "逗号分隔；当关联单进入上述任一状态或 Jira done 分类时，上线前就绪门禁放行（避免与上线后关 Done 形成死锁）",
			},
			{
				Key:         "doneStatusNames",
				Label:       "额外视为已关闭的状态名",
				Type:        "text",
				Advanced:    true,
				Placeholder: "Resolved,Closed,已关闭,已完成",
				HelpText:    "除 Jira 原生 statusCategory=done 外，额外判定为已完结的状态名",
			},
			{
				Key:         "nodeTransitionMapping",
				Label:       "流转节点回写 Jira 状态映射（每行 nodeId=Jira状态）",
				Type:        "textarea",
				Advanced:    true,
				Placeholder: "developing=In Progress\nverifying=In Review",
				HelpText:    "NexusWork 事项流转至对应节点后，自动向关联 Jira 工单追加交付摘要评论并推进至指定非终态（绝不自动关闭至 Done）",
			},
			{
				Key:          "allowAgentComment",
				Label:        "允许 AI 智能体通过 MCP 向 Jira 写评论",
				Type:         "boolean",
				Advanced:     true,
				DefaultValue: "false",
				HelpText:     "开启后智能体可追加带 [NexusWork AI] 署名与防回环标记的进展评论",
			},
			{
				Key:          "allowAgentTransition",
				Label:        "允许 AI 智能体通过 MCP 推进 Jira 非终态",
				Type:         "boolean",
				Advanced:     true,
				DefaultValue: "false",
				HelpText:     "开启后智能体可推进至进行中/评审中等非终态；终态 Done 永久硬红线禁止 AI 关闭",
			},
			{
				Key:      "webhookSecret",
				Label:    "Jira 入站 Webhook 校验密钥",
				Type:     "password",
				Secret:   true,
				Advanced: true,
				HelpText: "可选：校验 Jira Webhook 请求头 X-Webhook-Secret 或 X-Hub-Signature-256",
			},
			{
				Key:      "signingSecret",
				Label:    "NexusWork 宿主双向 HMAC 签名密钥",
				Type:     "password",
				Secret:   true,
				Advanced: true,
				HelpText: "建议生产环境配置，与 NexusWork 宿主通信启用防重放签名校验",
			},
		},
		GuardChecks: []sdk.GuardCheckSpec{
			{
				CapabilityKey: GuardNoUnresolvedBlockers,
				DisplayName:   "Jira 无未关闭阻塞单",
				Description:   "实时检查关联 Jira 工单是否存在未关闭的 is blocked by 阻塞依赖，适合挂载在提测或上线前流转边。",
			},
			{
				CapabilityKey: GuardSubtasksCompleted,
				DisplayName:   "Jira 子任务全部完结",
				Description:   "实时校验关联 Jira 工单下所有 Sub-task 均已处于完结状态，避免漏测或漏项上线。",
			},
			{
				CapabilityKey: GuardLinkedIssuesReady,
				DisplayName:   "Jira 关联工单已达可上线就绪态",
				Description:   "校验关联 Jira 工单已进入配置的就绪态（如 QA Passed / Approved / Done），避免上线前强卡 Done 造成死锁。",
			},
			{
				CapabilityKey: GuardAllLinkedIssuesDone,
				DisplayName:   "Jira 关联工单全部已关闭",
				Description:   "校验所有关联 Jira 工单均已到达终态（Done），适合挂载在上线完成后的归档收口流转边。",
			},
		},
		Actions: []sdk.ActionSpec{
			{
				ActionKey:   ActionRefreshSync,
				DisplayName: "刷新 Jira 状态",
				Description: "立即拉取最新 Jira 工单状态、迭代与自定义字段并同步回当前实体。",
			},
			{
				ActionKey:   ActionTriggerSyncNow,
				DisplayName: "立即同步 Jira 事项",
				Description: "无需等待定时巡检周期，立即按当前同步范围与动态映射规则拉取 Jira 实体并写入工作空间看板。",
			},
			{
				ActionKey:   ActionAddComment,
				DisplayName: "写入 Jira 评论",
				Description: "向当前绑定的 Jira 工单追加结构化进展评论（自动附防回环标记）。",
				Params: []sdk.ActionParamSpec{
					{Key: "issueKey", Label: "目标工单 Key（留空取首个关联单）", Type: "text", Placeholder: "ENG-398"},
					{Key: "comment", Label: "评论内容", Type: "textarea", Required: true, Placeholder: "输入要同步到 Jira 的进展说明"},
				},
			},
			{
				ActionKey:   ActionCreateIssue,
				DisplayName: "同步创建到 Jira",
				Description: "将当前 NexusWork 实体反向创建为 Jira 工单并自动建立外部关联。",
				Params: []sdk.ActionParamSpec{
					{Key: "projectKey", Label: "目标 Jira 项目 Key", Type: "text", Required: true, Placeholder: "ENG"},
					{Key: "issueType", Label: "Jira 工单类型", Type: "text", Required: true, DefaultValue: "Story", Placeholder: "Story / Task / Bug"},
				},
			},
			{
				ActionKey:   ActionTransition,
				DisplayName: "流转 / 关单 Jira 工单",
				Description: "人工确认后推进或关闭目标 Jira 工单状态（高危操作，禁止 AI 越权调用）。",
				Danger:      true,
				Params: []sdk.ActionParamSpec{
					{Key: "issueKey", Label: "目标工单 Key（留空取首个关联单）", Type: "text", Placeholder: "ENG-398"},
					{Key: "targetStatus", Label: "目标 Jira 状态名", Type: "text", Required: true, Placeholder: "In Review / Done"},
					{Key: "comment", Label: "附带说明（可选）", Type: "textarea"},
				},
			},
			{
				ActionKey:   ActionDryRunSync,
				DisplayName: "试跑同步检测",
				Description: "按当前同步范围与动态映射规则执行只读预演，汇报预计同步的容器、工单数量与被忽略项（不写入数据）。",
			},
		},
		MCPTools: []sdk.MCPToolSpec{
			{
				Name:        "search_issues",
				Description: "按 JQL 或关键词搜索 Jira 工单（只读），返回工单 Key、标题、状态、优先级、迭代与链接。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"jql":        map[string]any{"type": "string", "description": "Jira JQL 查询语句"},
						"query":      map[string]any{"type": "string", "description": "自然语言关键词（与 jql 二选一）"},
						"maxResults": map[string]any{"type": "integer", "description": "返回条数上限（默认 15，最大 30）"},
					},
				},
			},
			{
				Name:        "get_issue",
				Description: "读取单条 Jira 工单详情（只读），包含经脱敏与 ADF→Markdown 转换的验收标准、阻塞链、子任务与最新评论。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey"},
					"properties": map[string]any{
						"issueKey": map[string]any{"type": "string", "description": "Jira 工单 Key，如 ENG-398"},
					},
				},
			},
			{
				Name:        "list_transitions",
				Description: "查询目标 Jira 工单当前可流转的下一步状态列表（只读），明确标注哪些是终态。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey"},
					"properties": map[string]any{
						"issueKey": map[string]any{"type": "string", "description": "Jira 工单 Key"},
					},
				},
			},
			{
				Name:                "add_comment",
				Description:         "向 Jira 工单追加进展评论（需管理员在插件实例中开启 allowAgentComment），自动带 [NexusWork AI] 署名与防回环标记。",
				EntityScoped:        true,
				Danger:              true,
				AllowAgentConfigKey: "allowAgentComment",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey", "comment"},
					"properties": map[string]any{
						"issueKey": map[string]any{"type": "string", "description": "Jira 工单 Key"},
						"comment":  map[string]any{"type": "string", "description": "评论正文（Markdown/纯文本）"},
					},
				},
			},
			{
				Name:                "transition_issue",
				Description:         "推进 Jira 工单至非终态状态（需开启 allowAgentTransition）；硬编码永久禁止 AI 直接流转至 Done 终态。",
				EntityScoped:        true,
				Danger:              true,
				AllowAgentConfigKey: "allowAgentTransition",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"issueKey", "targetStatus"},
					"properties": map[string]any{
						"issueKey":     map[string]any{"type": "string", "description": "Jira 工单 Key"},
						"targetStatus": map[string]any{"type": "string", "description": "目标非终态状态名（如 In Progress / In Review）"},
						"comment":      map[string]any{"type": "string", "description": "附带进展评论（可选）"},
					},
				},
			},
		},
		EntityHooks: []string{"after_transition"},
		ScheduledJobs: []sdk.ScheduledJobSpec{
			{
				JobKey:          JobIncrementalSync,
				DisplayName:     "Jira 增量镜像兜底同步",
				Description:     "定时增量同步符合范围与映射规则的 Jira 项目、迭代、版本与工单至 NexusWork 原生实体。",
				IntervalSeconds: 900,
			},
		},
		SupportsWebhook:   true,
		SupportsMultiInst: true,
	}
}
