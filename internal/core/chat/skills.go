package chat

import (
	"errors"
	"strings"
	"unicode"
)

type Skill struct{ Command, Title, Prompt string }

func DefaultSkills() []Skill {
	return []Skill{
		{"translate", "翻译", "将以下内容翻译成中文；如果原文已是中文，则翻译成英文。只输出译文。"},
		{"summarize", "总结", "用要点总结以下内容，保留关键数字与结论。"},
		{"polish", "润色", "润色以下文字，使表达更清晰自然，保持原意与语言。"},
		{"explain", "解释代码", "逐段解释以下代码的作用，并指出潜在问题。"},
	}
}

type Skills struct{ prompts map[string]string }

// NewSkills validates the complete library atomically. Seed with DefaultSkills
// on first use; an explicitly saved empty library stays empty.
func NewSkills(items []Skill) (Skills, error) {
	prompts := make(map[string]string, len(items))
	for _, item := range items {
		command := strings.TrimLeft(strings.TrimSpace(item.Command), "/")
		command = strings.ToLower(strings.Join(strings.Fields(command), ""))
		if command == "" || strings.ContainsAny(command, `/\`) || strings.ContainsFunc(command, unicode.IsControl) {
			return Skills{}, errors.New("invalidSkillCommand")
		}
		if _, exists := prompts[command]; exists {
			return Skills{}, errors.New("duplicateSkillCommand")
		}
		prompts[command] = item.Prompt
	}
	return Skills{prompts}, nil
}

type ExpandedInput struct{ Display, Prompt, SearchQuery string }

func (s Skills) Expand(input string) ExpandedInput {
	out := ExpandedInput{input, input, input}
	token, slash := strings.CutPrefix(strings.TrimSpace(input), "/")
	if !slash {
		return out
	}
	end := strings.IndexFunc(token, unicode.IsSpace)
	if end < 0 {
		end = len(token)
	}
	if prompt, ok := s.prompts[strings.ToLower(token[:end])]; ok {
		out.SearchQuery = strings.TrimSpace(token[end:])
		out.Prompt = prompt + "\n\n" + out.SearchQuery
	}
	return out
}
