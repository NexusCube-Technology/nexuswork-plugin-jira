package jira

import (
	"fmt"
	"strings"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

// ADFToMarkdown 将 Jira Cloud REST v3 的 Atlassian Document Format (JSON AST)
// 或 Jira Server/DC v2 的纯文本/Wiki 描述统一转为干净脱敏的 Markdown 文本。
func ADFToMarkdown(raw any) string {
	if raw == nil {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return sdk.MaskSensitiveText(strings.TrimSpace(v))
	case map[string]any:
		var sb strings.Builder
		renderADFNode(&sb, v, 0)
		return sdk.MaskSensitiveText(strings.TrimSpace(sb.String()))
	default:
		return ""
	}
}

// MarkdownToADF 将简洁的 Markdown / 多行文本封装为合法的 Jira Cloud v3 ADF 文档结构。
func MarkdownToADF(text string) map[string]any {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n"), "\n")
	blocks := make([]any, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "### ") {
			blocks = append(blocks, adfHeading(3, strings.TrimSpace(trimmed[4:])))
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			blocks = append(blocks, adfHeading(2, strings.TrimSpace(trimmed[3:])))
			continue
		}
		if strings.HasPrefix(trimmed, "# ") {
			blocks = append(blocks, adfHeading(1, strings.TrimSpace(trimmed[2:])))
			continue
		}
		blocks = append(blocks, map[string]any{
			"type": "paragraph",
			"content": []any{
				map[string]any{"type": "text", "text": trimmed},
			},
		})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{
			"type": "paragraph",
			"content": []any{
				map[string]any{"type": "text", "text": " "},
			},
		})
	}
	return map[string]any{
		"type":    "doc",
		"version": 1,
		"content": blocks,
	}
}

func adfHeading(level int, text string) map[string]any {
	return map[string]any{
		"type":  "heading",
		"attrs": map[string]any{"level": level},
		"content": []any{
			map[string]any{"type": "text", "text": text},
		},
	}
}

func renderADFNode(sb *strings.Builder, node map[string]any, depth int) {
	nodeType, _ := node["type"].(string)
	content, _ := node["content"].([]any)
	attrs, _ := node["attrs"].(map[string]any)

	switch nodeType {
	case "doc":
		for _, child := range content {
			if m, ok := child.(map[string]any); ok {
				renderADFNode(sb, m, depth)
			}
		}
	case "heading":
		lvl := 2
		if rawLvl, ok := attrs["level"].(float64); ok && rawLvl >= 1 && rawLvl <= 6 {
			lvl = int(rawLvl)
		}
		sb.WriteString(strings.Repeat("#", lvl) + " ")
		renderADFChildren(sb, content, depth)
		sb.WriteString("\n\n")
	case "paragraph":
		renderADFChildren(sb, content, depth)
		sb.WriteString("\n\n")
	case "bulletList":
		for _, child := range content {
			if m, ok := child.(map[string]any); ok {
				sb.WriteString(strings.Repeat("  ", depth) + "- ")
				renderADFListItem(sb, m, depth+1)
			}
		}
		sb.WriteString("\n")
	case "orderedList":
		for i, child := range content {
			if m, ok := child.(map[string]any); ok {
				sb.WriteString(fmt.Sprintf("%s%d. ", strings.Repeat("  ", depth), i+1))
				renderADFListItem(sb, m, depth+1)
			}
		}
		sb.WriteString("\n")
	case "codeBlock":
		lang, _ := attrs["language"].(string)
		sb.WriteString("```" + lang + "\n")
		renderADFChildren(sb, content, depth)
		sb.WriteString("\n```\n\n")
	case "blockquote":
		var inner strings.Builder
		renderADFChildren(&inner, content, depth)
		for _, line := range strings.Split(strings.TrimSpace(inner.String()), "\n") {
			sb.WriteString("> " + line + "\n")
		}
		sb.WriteString("\n")
	case "rule":
		sb.WriteString("---\n\n")
	case "hardBreak":
		sb.WriteString("\n")
	case "mention":
		if txt, ok := attrs["text"].(string); ok && txt != "" {
			sb.WriteString(txt)
		}
	case "inlineCard":
		if u, ok := attrs["url"].(string); ok && u != "" {
			sb.WriteString(u)
		}
	case "text":
		txt, _ := node["text"].(string)
		marks, _ := node["marks"].([]any)
		sb.WriteString(applyADFMarks(txt, marks))
	case "table":
		for rIdx, row := range content {
			rowMap, ok := row.(map[string]any)
			if !ok {
				continue
			}
			cells, _ := rowMap["content"].([]any)
			if len(cells) == 0 {
				continue
			}
			cols := make([]string, 0, len(cells))
			for _, cell := range cells {
				var cBuf strings.Builder
				if cm, ok := cell.(map[string]any); ok {
					cc, _ := cm["content"].([]any)
					renderADFChildren(&cBuf, cc, depth)
				}
				cols = append(cols, strings.ReplaceAll(strings.TrimSpace(cBuf.String()), "\n", " "))
			}
			sb.WriteString("| " + strings.Join(cols, " | ") + " |\n")
			if rIdx == 0 {
				sep := make([]string, len(cols))
				for i := range sep {
					sep[i] = "---"
				}
				sb.WriteString("| " + strings.Join(sep, " | ") + " |\n")
			}
		}
		sb.WriteString("\n")
	default:
		renderADFChildren(sb, content, depth)
	}
}

func renderADFListItem(sb *strings.Builder, item map[string]any, nextDepth int) {
	content, _ := item["content"].([]any)
	var line strings.Builder
	for i, child := range content {
		m, ok := child.(map[string]any)
		if !ok {
			continue
		}
		if i > 0 {
			line.WriteString("\n")
		}
		renderADFNode(&line, m, nextDepth)
	}
	sb.WriteString(strings.TrimSpace(line.String()) + "\n")
}

func renderADFChildren(sb *strings.Builder, children []any, depth int) {
	for _, child := range children {
		if m, ok := child.(map[string]any); ok {
			renderADFNode(sb, m, depth)
		}
	}
}

func applyADFMarks(text string, marks []any) string {
	out := text
	for _, rawMark := range marks {
		m, ok := rawMark.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["type"].(string)
		switch t {
		case "strong":
			out = "**" + out + "**"
		case "em":
			out = "*" + out + "*"
		case "code":
			out = "`" + out + "`"
		case "strike":
			out = "~~" + out + "~~"
		case "link":
			if attrs, ok := m["attrs"].(map[string]any); ok {
				if href, _ := attrs["href"].(string); href != "" {
					out = fmt.Sprintf("[%s](%s)", out, href)
				}
			}
		}
	}
	return out
}
