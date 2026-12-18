# nexuswork-plugin-jira

[NexusWork](https://github.com/NexusCube-Technology/nexuswork-registry) 官方开源 **Jira 协同与无感同步插件**（Apache-2.0 协议，基于 `nexuswork-plugin-sdk-go` Protocol v1.1 构建）。

## 核心特性

- **双引擎协议原生兼容**：一套轻量二进制同时支持 **Jira Cloud（REST v3 + ADF ↔ Markdown 双向转换）** 与 **Jira Server / Data Center（REST v2 + PAT Bearer / Basic Auth）**。
- **双边 100% 动态实体类型映射**：点击「测试 / 刷新元数据」自动拉取 Jira 项目的 `Project`、`Sprint`（Scrum 自动呈现、Kanban 自动隐藏）、`Fix Version`、全部 `Issue Types`、`Priorities` 与自定义字段（自动翻译 `customfield_xxxxx`），前端直接下拉映射到当前 NexusWork 空间的任意动态实体，**全程零硬编码**。
- **无感镜像与多上级挂载**：支持默认按需关联与开启自动同步两档模式；同步生成的事项自动保留多父级 `CONTAINS` 挂载（同时归属项目/Epic 与迭代 `Sprint`）与发布单 `RELATES_TO` 关联，Jira 改排迭代时自动平滑切边，不丢失交付物。
- **4 条不死锁工作流门禁**：
  - 上线前：`jira.no_unresolved_blockers`、`jira.subtasks_completed`、`jira.linked_issues_ready`（校验达就绪态而非强卡 `Done`，彻底消除上线死锁）；
  - 归档收口：`jira.all_linked_issues_done`。
- **AI 上下文注入与终态硬红线**：认领事项自动注入脱敏后的 Jira 验收标准、阻塞链、子任务与最新讨论；提供 5 个分权 MCP 工具（3 只读 + 2 受控写），**代码级永久禁止 AI 直接关闭至 `Done` 终态**。

## 容器运行

```bash
podman run -d --name nexuswork-plugin-jira -p 8080:8080 \
  ghcr.io/nexuscube-technology/nexuswork-plugin-jira:1.0.0
```
