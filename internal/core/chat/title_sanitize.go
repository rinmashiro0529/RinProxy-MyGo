package chat

import (
	"regexp"
	"strings"
)

const (
	maxConversationTitleRunes  = 30
	maxTitlePromptSnippetRunes = 600
)

var (
	reTitleCodeFenceLine   = regexp.MustCompile("^(?:`{3,}|~{3,})")
	reTitleDividerLine     = regexp.MustCompile(`^[-*_=—–\s]+$`)
	reTitleQuotePrefix     = regexp.MustCompile(`^>\s*`)
	reTitleHeadingPrefix   = regexp.MustCompile(`^#{1,6}(?:\s+|$)`)
	reTitleUnorderedPrefix = regexp.MustCompile(`^[-*+]\s+`)
	reTitleOrderedPrefix   = regexp.MustCompile(`^\d{1,2}(?:[.)．]\s+|、\s*)`)
	reTitleTrailingATX     = regexp.MustCompile(`\s+#{1,6}\s*$`)
	reTitleTrailingDivider = regexp.MustCompile(`\s+(?:-{3,}|\*{3,}|_{3,}|={3,})(?:[\s#].*)?$`)
	reTitleInlineCode      = regexp.MustCompile("`([^`]*)`")
	reTitleBoldAsterisk    = regexp.MustCompile(`\*\*\s*([^*]+?)\s*\*\*`)
	reTitleBoldUnderscore  = regexp.MustCompile(`__\s*([^_]+?)\s*__`)
	reTitleItalicAsterisk  = regexp.MustCompile(`(^|[\s(（【\[《"“'‘:：—–-])\*([^\s*](?:[^*]*?[^\s*])?)\*($|[\s.,!?;:，。！？；：)）】\]》"”'’—–-])`)
	reTitleMetaColonPrefix = regexp.MustCompile(`(?i)^(?:对话标题|会话标题|标题概括|概括标题|文章标题|标题建议|建议标题|简短标题|总结标题|对话主题|会话主题|主题概括|标题|主题|概括|chat\s+title|conversation\s+title|summary\s+title|title|subject|topic)\s*(?:[:：]\s*|\s+[-—–]\s+)`)
	reTitleMetaCNPrefix    = regexp.MustCompile(`^(?:对话标题|会话标题|标题概括|概括标题|文章标题|标题建议|建议标题|简短标题|总结标题|对话主题|会话主题|主题概括|标题|主题|概括)\s+`)
)

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func collapseTitleWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func stripTitleMarkdownBlockPrefixes(s string) string {
	for {
		prev := s
		s = strings.TrimSpace(s)
		s = reTitleQuotePrefix.ReplaceAllString(s, "")
		s = strings.TrimSpace(s)
		s = reTitleHeadingPrefix.ReplaceAllString(s, "")
		s = strings.TrimSpace(s)
		s = reTitleUnorderedPrefix.ReplaceAllString(s, "")
		s = strings.TrimSpace(s)
		s = reTitleOrderedPrefix.ReplaceAllString(s, "")
		s = strings.TrimSpace(s)
		if s == prev {
			return s
		}
	}
}

func stripTitleMarkdownInline(s string) string {
	for {
		prev := s
		s = reTitleInlineCode.ReplaceAllString(s, "$1")
		s = strings.ReplaceAll(s, "`", "")
		s = reTitleBoldAsterisk.ReplaceAllString(s, "$1")
		s = reTitleBoldUnderscore.ReplaceAllString(s, "$1")
		s = reTitleItalicAsterisk.ReplaceAllString(s, "${1}${2}${3}")
		s = strings.TrimSpace(s)
		for strings.HasPrefix(s, "**") {
			s = strings.TrimSpace(strings.TrimPrefix(s, "**"))
		}
		for strings.HasSuffix(s, "**") {
			s = strings.TrimSpace(strings.TrimSuffix(s, "**"))
		}
		for strings.HasPrefix(s, "__") {
			s = strings.TrimSpace(strings.TrimPrefix(s, "__"))
		}
		for strings.HasSuffix(s, "__") {
			s = strings.TrimSpace(strings.TrimSuffix(s, "__"))
		}
		if len(s) >= 2 && strings.HasPrefix(s, "_") && strings.HasSuffix(s, "_") && !strings.Contains(s[1:len(s)-1], "_") {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
		if strings.HasPrefix(s, "*") && len(s) > 1 && s[1] != ' ' && s[1] != '\t' {
			s = strings.TrimSpace(s[1:])
		}
		if s == prev {
			return s
		}
	}
}

func stripTitleWrappingQuotes(s string) string {
	for {
		prev := s
		s = strings.TrimSpace(s)
		switch {
		case len(s) >= 2 && strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) && !strings.Contains(s[1:len(s)-1], `"`):
			s = s[1 : len(s)-1]
		case len(s) >= 2 && strings.HasPrefix(s, `'`) && strings.HasSuffix(s, `'`) && !strings.Contains(s[1:len(s)-1], `'`):
			s = s[1 : len(s)-1]
		case strings.HasPrefix(s, "“") && strings.HasSuffix(s, "”"):
			inner := strings.TrimSuffix(strings.TrimPrefix(s, "“"), "”")
			if !strings.ContainsAny(inner, "“”") {
				s = inner
			}
		case strings.HasPrefix(s, "‘") && strings.HasSuffix(s, "’"):
			inner := strings.TrimSuffix(strings.TrimPrefix(s, "‘"), "’")
			if !strings.ContainsAny(inner, "‘’") {
				s = inner
			}
		case strings.HasPrefix(s, `"`) && !strings.Contains(s[1:], `"`):
			s = s[1:]
		case strings.HasSuffix(s, `"`) && !strings.Contains(s[:len(s)-1], `"`):
			s = s[:len(s)-1]
		case strings.HasPrefix(s, "“") && !strings.ContainsAny(strings.TrimPrefix(s, "“"), "“”"):
			s = strings.TrimPrefix(s, "“")
		case strings.HasSuffix(s, "”") && !strings.ContainsAny(strings.TrimSuffix(s, "”"), "“”"):
			s = strings.TrimSuffix(s, "”")
		case strings.HasPrefix(s, "‘") && !strings.ContainsAny(strings.TrimPrefix(s, "‘"), "‘’"):
			s = strings.TrimPrefix(s, "‘")
		case strings.HasSuffix(s, "’") && !strings.ContainsAny(strings.TrimSuffix(s, "’"), "‘’"):
			s = strings.TrimSuffix(s, "’")
		case strings.HasPrefix(s, `'`) && !strings.Contains(s[1:], `'`):
			s = s[1:]
		}
		s = strings.TrimSpace(s)
		if s == prev {
			return s
		}
	}
}

func isStandaloneTitleMetaHeading(s string) bool {
	normalized := strings.ToLower(strings.TrimSpace(s))
	normalized = strings.TrimRight(normalized, ":：-—–")
	normalized = collapseTitleWhitespace(normalized)
	switch normalized {
	case "标题", "标题概括", "概括标题", "对话标题", "会话标题", "文章标题",
		"标题建议", "建议标题", "简短标题", "总结标题",
		"对话主题", "会话主题", "主题", "主题概括", "概括", "总结", "摘要",
		"title", "chat title", "conversation title", "summary title",
		"subject", "topic", "summary":
		return true
	default:
		return false
	}
}

func sanitizeConversationTitleLine(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || reTitleCodeFenceLine.MatchString(line) || reTitleDividerLine.MatchString(line) {
		return ""
	}
	for range 8 {
		prev := line
		line = collapseTitleWhitespace(line)
		if line == "" || reTitleDividerLine.MatchString(line) {
			return ""
		}
		line = stripTitleMarkdownBlockPrefixes(line)
		line = reTitleTrailingATX.ReplaceAllString(line, "")
		line = reTitleTrailingDivider.ReplaceAllString(line, "")
		line = stripTitleMarkdownInline(line)
		line = stripTitleWrappingQuotes(line)
		line = reTitleMetaColonPrefix.ReplaceAllString(line, "")
		line = reTitleMetaCNPrefix.ReplaceAllString(line, "")
		line = collapseTitleWhitespace(line)
		if line == prev {
			break
		}
	}
	if line == "" || reTitleDividerLine.MatchString(line) || isStandaloneTitleMetaHeading(line) {
		return ""
	}
	return line
}

// SanitizeConversationTitle cleans raw LLM-generated conversation title text by
// stripping Markdown syntax, decorative dividers, meta-label prefixes/headings,
// and wrapping quotes while preserving CJK book titles (《...》).
func SanitizeConversationTitle(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		candidate := sanitizeConversationTitleLine(line)
		if candidate == "" {
			continue
		}
		candidate = strings.TrimSpace(truncateRunes(candidate, maxConversationTitleRunes))
		if candidate != "" {
			return candidate
		}
	}
	return ""
}
