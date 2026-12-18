package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

// Client 双引擎 Jira HTTP 客户端（无缝支持 Cloud REST v3 与 Server/DC REST v2 + Agile 1.0）
type Client struct {
	BaseURL    string
	AuthMode   string // cloud_basic | pat_bearer | server_basic
	Username   string
	APIToken   string
	HTTPClient *http.Client
}

// NewClientFromConfig 从 NexusWork 解密配置构建双引擎客户端
func NewClientFromConfig(cfg sdk.ConfigMap) (*Client, error) {
	base := strings.TrimRight(cfg.Get("jiraBaseUrl"), "/")
	if base == "" {
		return nil, fmt.Errorf("缺少必填配置：jiraBaseUrl")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("jiraBaseUrl 必须以 http:// 或 https:// 开头")
	}
	token := cfg.Get("apiToken")
	if token == "" {
		return nil, fmt.Errorf("缺少必填配置：apiToken")
	}
	mode := cfg.Get("authMode")
	if mode == "" {
		mode = "cloud_basic"
	}
	username := cfg.Get("username")
	if (mode == "cloud_basic" || mode == "server_basic") && username == "" {
		return nil, fmt.Errorf("鉴权模式 %s 要求填写账号邮箱/用户名（username）", mode)
	}
	return &Client{
		BaseURL:  base,
		AuthMode: mode,
		Username: username,
		APIToken: token,
		HTTPClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}, nil
}

// IsCloudV3 判断是否使用 Jira Cloud REST v3 与 ADF 协议
func (c *Client) IsCloudV3() bool {
	return c.AuthMode == "cloud_basic"
}

func (c *Client) apiPrefix() string {
	if c.IsCloudV3() {
		return "/rest/api/3"
	}
	return "/rest/api/2"
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch c.AuthMode {
	case "pat_bearer":
		req.Header.Set("Authorization", "Bearer "+c.APIToken)
	default:
		cred := base64.StdEncoding.EncodeToString([]byte(c.Username + ":" + c.APIToken))
		req.Header.Set("Authorization", "Basic "+cred)
	}

	hc := c.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("请求 Jira 失败：%w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("读取 Jira 响应失败：%w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBody))
		if len(msg) > 240 {
			msg = msg[:240] + "…"
		}
		return fmt.Errorf("Jira API 返回 HTTP %d：%s", resp.StatusCode, msg)
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("解析 Jira 响应 JSON 失败：%w", err)
		}
	}
	return nil
}

// ==================== Jira 领域 DTO ====================

type UserInfo struct {
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
	AccountID    string `json:"accountId"`
	Name         string `json:"name"`
}

type Project struct {
	ID         string      `json:"id"`
	Key        string      `json:"key"`
	Name       string      `json:"name"`
	IssueTypes []IssueType `json:"issueTypes,omitempty"`
}

type IssueType struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Subtask bool   `json:"subtask"`
}

type Priority struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type FieldMeta struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Custom bool   `json:"custom"`
}

type Board struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // scrum | kanban
}

type Sprint struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"` // active | future | closed
	StartDate string `json:"startDate,omitempty"`
	EndDate   string `json:"endDate,omitempty"`
	Goal      string `json:"goal,omitempty"`
}

type Version struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ReleaseDate string `json:"releaseDate,omitempty"`
	Released    bool   `json:"released"`
}

type StatusCategory struct {
	Key  string `json:"key"` // new | indeterminate | done
	Name string `json:"name"`
}

type Status struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	StatusCategory StatusCategory `json:"statusCategory"`
}

type Transition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	To   Status `json:"to"`
}

type Comment struct {
	ID      string   `json:"id"`
	Author  UserInfo `json:"author"`
	Body    any      `json:"body"`
	Created string   `json:"created"`
	Updated string   `json:"updated"`
}

type SubtaskRef struct {
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
		Status  Status `json:"status"`
	} `json:"fields"`
}

type IssueLink struct {
	Type struct {
		Name    string `json:"name"`
		Inward  string `json:"inward"`
		Outward string `json:"outward"`
	} `json:"type"`
	InwardIssue  *LinkedIssueRef `json:"inwardIssue,omitempty"`
	OutwardIssue *LinkedIssueRef `json:"outwardIssue,omitempty"`
}

type LinkedIssueRef struct {
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
		Status  Status `json:"status"`
	} `json:"fields"`
}

type Issue struct {
	ID         string         `json:"id"`
	Key        string         `json:"key"`
	Self       string         `json:"self,omitempty"`
	RawFields  map[string]any `json:"fields"`
	Summary    string
	DescMD     string
	IssueType  string
	Status     Status
	Priority   string
	ProjectKey string
	Assignee   string
	ParentKey  string
	SprintID   int
	SprintName string
	Labels     []string
	Versions   []Version
	DueDate    string
	Updated    string
	Subtasks   []SubtaskRef
	IssueLinks []IssueLink
	Comments   []Comment
}

// ParseIssueNormalized 从任意 Jira v2/v3 原始 fields 字典提取统一标准化 Issue 模型
func ParseIssueNormalized(raw map[string]any) Issue {
	var issue Issue
	issue.ID, _ = raw["id"].(string)
	issue.Key, _ = raw["key"].(string)
	issue.Self, _ = raw["self"].(string)
	fields, _ := raw["fields"].(map[string]any)
	issue.RawFields = fields
	if fields == nil {
		return issue
	}

	issue.Summary, _ = fields["summary"].(string)
	issue.DescMD = ADFToMarkdown(fields["description"])
	issue.DueDate, _ = fields["duedate"].(string)
	issue.Updated, _ = fields["updated"].(string)

	if it, ok := fields["issuetype"].(map[string]any); ok {
		issue.IssueType, _ = it["name"].(string)
	}
	if st, ok := fields["status"].(map[string]any); ok {
		issue.Status.ID, _ = st["id"].(string)
		issue.Status.Name, _ = st["name"].(string)
		if cat, ok := st["statusCategory"].(map[string]any); ok {
			issue.Status.StatusCategory.Key, _ = cat["key"].(string)
			issue.Status.StatusCategory.Name, _ = cat["name"].(string)
		}
	}
	if pr, ok := fields["priority"].(map[string]any); ok {
		issue.Priority, _ = pr["name"].(string)
	}
	if proj, ok := fields["project"].(map[string]any); ok {
		issue.ProjectKey, _ = proj["key"].(string)
	}
	if ass, ok := fields["assignee"].(map[string]any); ok {
		issue.Assignee, _ = ass["displayName"].(string)
	}
	if parent, ok := fields["parent"].(map[string]any); ok {
		issue.ParentKey, _ = parent["key"].(string)
	}
	// 兼容 Jira Server/DC Epic Link（若无 parent 字段）
	if issue.ParentKey == "" {
		for k, v := range fields {
			if strings.HasPrefix(k, "customfield_") {
				if s, ok := v.(string); ok && strings.Contains(s, "-") && len(s) <= 24 && isLikelyIssueKey(s) {
					// 仅当键名或配置指示时 fallback；这里保留显式 epic 字段名
					if k == "customfield_10014" || k == "customfield_10008" {
						issue.ParentKey = s
						break
					}
				}
			}
		}
	}

	if rawLabels, ok := fields["labels"].([]any); ok {
		for _, rl := range rawLabels {
			if s, ok := rl.(string); ok && strings.TrimSpace(s) != "" {
				issue.Labels = append(issue.Labels, strings.TrimSpace(s))
			}
		}
	}

	if rawVers, ok := fields["fixVersions"].([]any); ok {
		for _, rv := range rawVers {
			if vm, ok := rv.(map[string]any); ok {
				v := Version{}
				v.ID, _ = vm["id"].(string)
				v.Name, _ = vm["name"].(string)
				v.ReleaseDate, _ = vm["releaseDate"].(string)
				v.Released, _ = vm["released"].(bool)
				if v.Name != "" {
					issue.Versions = append(issue.Versions, v)
				}
			}
		}
	}

	// 动态提取 Sprint（兼容 Cloud `sprint` / `customfield_10020` 对象数组 与 Server 字符串格式）
	extractSprintFromFields(fields, &issue)

	if rawSubs, ok := fields["subtasks"].([]any); ok {
		b, _ := json.Marshal(rawSubs)
		_ = json.Unmarshal(b, &issue.Subtasks)
	}
	if rawLinks, ok := fields["issuelinks"].([]any); ok {
		b, _ := json.Marshal(rawLinks)
		_ = json.Unmarshal(b, &issue.IssueLinks)
	}
	if rawCommentObj, ok := fields["comment"].(map[string]any); ok {
		if list, ok := rawCommentObj["comments"].([]any); ok {
			b, _ := json.Marshal(list)
			_ = json.Unmarshal(b, &issue.Comments)
		}
	}
	return issue
}

func extractSprintFromFields(fields map[string]any, issue *Issue) {
	// 优先查标准 sprint 字段，其次扫描 customfield_* 中的 sprint 对象数组
	tryExtract := func(val any) bool {
		switch v := val.(type) {
		case map[string]any:
			name, _ := v["name"].(string)
			idNum, ok := v["id"].(float64)
			if ok && name != "" {
				issue.SprintID = int(idNum)
				issue.SprintName = name
				return true
			}
		case []any:
			var pickedID int
			var pickedName string
			for _, elem := range v {
				if m, ok := elem.(map[string]any); ok {
					name, _ := m["name"].(string)
					idNum, idOK := m["id"].(float64)
					state, _ := m["state"].(string)
					if idOK && name != "" {
						// 优先取活跃迭代，否则取最后一个
						if state == "active" {
							issue.SprintID = int(idNum)
							issue.SprintName = name
							return true
						}
						pickedID = int(idNum)
						pickedName = name
					}
				}
			}
			if pickedID > 0 {
				issue.SprintID = pickedID
				issue.SprintName = pickedName
				return true
			}
		}
		return false
	}

	if v, ok := fields["sprint"]; ok && tryExtract(v) {
		return
	}
	if v, ok := fields["customfield_10020"]; ok && tryExtract(v) {
		return
	}
	for k, v := range fields {
		if !strings.HasPrefix(k, "customfield_") {
			continue
		}
		if arr, ok := v.([]any); ok && len(arr) > 0 {
			if m, ok := arr[0].(map[string]any); ok {
				if _, hasBoard := m["boardId"]; hasBoard {
					if tryExtract(arr) {
						return
					}
				}
			}
		}
	}
}

func isLikelyIssueKey(s string) bool {
	parts := strings.Split(s, "-")
	if len(parts) != 2 || len(parts[0]) < 2 || len(parts[1]) == 0 {
		return false
	}
	for _, r := range parts[0] {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	_, err := strconv.Atoi(parts[1])
	return err == nil
}

// ExtractFieldString 将 Jira 任意标准或自定义字段值转为人类可读字符串
func ExtractFieldString(fields map[string]any, fieldID string) string {
	if fields == nil || strings.TrimSpace(fieldID) == "" {
		return ""
	}
	raw, ok := fields[fieldID]
	if !ok || raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case map[string]any:
		for _, key := range []string{"displayName", "name", "value", "key"} {
			if s, ok := v[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	case []any:
		parts := make([]string, 0, len(v))
		for _, elem := range v {
			if s := ExtractFieldString(map[string]any{"_": elem}, "_"); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

// ==================== API 操作方法 ====================

func (c *Client) VerifyAuth(ctx context.Context) (*UserInfo, error) {
	var user UserInfo
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/myself", nil, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	var projects []Project
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project", nil, &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func (c *Client) GetProject(ctx context.Context, projectKey string) (*Project, error) {
	var proj Project
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+url.PathEscape(projectKey), nil, &proj); err != nil {
		return nil, err
	}
	return &proj, nil
}

func (c *Client) ListIssueTypes(ctx context.Context) ([]IssueType, error) {
	var types []IssueType
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/issuetype", nil, &types); err != nil {
		return nil, err
	}
	return types, nil
}

func (c *Client) ListPriorities(ctx context.Context) ([]Priority, error) {
	var priorities []Priority
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/priority", nil, &priorities); err != nil {
		return nil, err
	}
	return priorities, nil
}

func (c *Client) ListFields(ctx context.Context) ([]FieldMeta, error) {
	var fields []FieldMeta
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/field", nil, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func (c *Client) ListProjectVersions(ctx context.Context, projectKey string) ([]Version, error) {
	var versions []Version
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+url.PathEscape(projectKey)+"/versions", nil, &versions); err != nil {
		return nil, err
	}
	return versions, nil
}

func (c *Client) ListProjectStatuses(ctx context.Context, projectKey string) ([]string, error) {
	var groups []struct {
		Statuses []Status `json:"statuses"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/project/"+url.PathEscape(projectKey)+"/statuses", nil, &groups); err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for _, g := range groups {
		for _, st := range g.Statuses {
			name := strings.TrimSpace(st.Name)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; !ok {
				seen[name] = struct{}{}
				out = append(out, name)
			}
		}
	}
	return out, nil
}

func (c *Client) ListBoards(ctx context.Context, projectKey string) ([]Board, error) {
	q := url.Values{}
	if strings.TrimSpace(projectKey) != "" {
		q.Set("projectKeyOrId", strings.TrimSpace(projectKey))
	}
	var resp struct {
		Values []Board `json:"values"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/rest/agile/1.0/board?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Values, nil
}

func (c *Client) ListBoardSprints(ctx context.Context, boardID int, state string) ([]Sprint, error) {
	q := url.Values{}
	if strings.TrimSpace(state) != "" {
		q.Set("state", strings.TrimSpace(state))
	}
	var resp struct {
		Values []Sprint `json:"values"`
	}
	path := fmt.Sprintf("/rest/agile/1.0/board/%d/sprint?%s", boardID, q.Encode())
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Values, nil
}

func (c *Client) SearchIssues(ctx context.Context, jql string, maxResults int) ([]Issue, error) {
	if maxResults <= 0 || maxResults > 50 {
		maxResults = 30
	}
	var resp struct {
		Issues []map[string]any `json:"issues"`
	}
	if c.IsCloudV3() {
		payload := map[string]any{
			"jql":        jql,
			"maxResults": maxResults,
			"fields":     []string{"*navigable", "description", "comment", "subtasks", "issuelinks", "parent", "fixVersions", "labels", "sprint", "components"},
		}
		if err := c.doJSON(ctx, http.MethodPost, c.apiPrefix()+"/search/jql", payload, &resp); err != nil {
			// 回退兼容部分 Cloud / Mock 实现的 /search 端点
			if err2 := c.doJSON(ctx, http.MethodPost, c.apiPrefix()+"/search", payload, &resp); err2 != nil {
				return nil, err
			}
		}
	} else {
		payload := map[string]any{
			"jql":        jql,
			"maxResults": maxResults,
		}
		if err := c.doJSON(ctx, http.MethodPost, c.apiPrefix()+"/search", payload, &resp); err != nil {
			return nil, err
		}
	}
	out := make([]Issue, 0, len(resp.Issues))
	for _, raw := range resp.Issues {
		out = append(out, ParseIssueNormalized(raw))
	}
	return out, nil
}

func (c *Client) GetIssue(ctx context.Context, issueKey string) (*Issue, error) {
	var raw map[string]any
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+url.PathEscape(strings.TrimSpace(issueKey)), nil, &raw); err != nil {
		return nil, err
	}
	issue := ParseIssueNormalized(raw)
	return &issue, nil
}

func (c *Client) ListTransitions(ctx context.Context, issueKey string) ([]Transition, error) {
	var resp struct {
		Transitions []Transition `json:"transitions"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.apiPrefix()+"/issue/"+url.PathEscape(strings.TrimSpace(issueKey))+"/transitions", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Transitions, nil
}

func (c *Client) TransitionIssue(ctx context.Context, issueKey, transitionID string) error {
	payload := map[string]any{
		"transition": map[string]any{"id": transitionID},
	}
	return c.doJSON(ctx, http.MethodPost, c.apiPrefix()+"/issue/"+url.PathEscape(strings.TrimSpace(issueKey))+"/transitions", payload, nil)
}

func (c *Client) AddComment(ctx context.Context, issueKey, text string) error {
	var payload map[string]any
	if c.IsCloudV3() {
		payload = map[string]any{"body": MarkdownToADF(text)}
	} else {
		payload = map[string]any{"body": text}
	}
	return c.doJSON(ctx, http.MethodPost, c.apiPrefix()+"/issue/"+url.PathEscape(strings.TrimSpace(issueKey))+"/comment", payload, nil)
}

func (c *Client) CreateIssue(ctx context.Context, projectKey, issueType, summary, description string) (string, error) {
	fields := map[string]any{
		"project":   map[string]any{"key": strings.TrimSpace(projectKey)},
		"issuetype": map[string]any{"name": strings.TrimSpace(issueType)},
		"summary":   strings.TrimSpace(summary),
	}
	if strings.TrimSpace(description) != "" {
		if c.IsCloudV3() {
			fields["description"] = MarkdownToADF(description)
		} else {
			fields["description"] = description
		}
	}
	var resp struct {
		Key string `json:"key"`
	}
	if err := c.doJSON(ctx, http.MethodPost, c.apiPrefix()+"/issue", map[string]any{"fields": fields}, &resp); err != nil {
		return "", err
	}
	return resp.Key, nil
}

// BrowseURL 拼接 Jira 工单或项目的浏览器直达链接
func (c *Client) BrowseURL(key string) string {
	return c.BaseURL + "/browse/" + strings.TrimSpace(key)
}
