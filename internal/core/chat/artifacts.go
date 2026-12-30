package chat

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var ErrArtifact = errors.New("artifactNotFound")

type ArtifactBlock struct {
	Kind      string `json:"kind"`
	Language  string `json:"language"`
	Title     string `json:"title"`
	Code      string `json:"code"`
	LineCount int    `json:"lineCount"`
	HasScript bool   `json:"hasScript"`
}

// Index counts every closed fence, not just previewable languages. Match the
// marker length and trimStart rules used by hasTrailingUnclosedFence.
func artifactAt(text string, index int) (ArtifactBlock, error) {
	if index < 0 {
		return ArtifactBlock{}, ErrArtifact
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var marker, lang string
	var start int
	for n, raw := range lines {
		line := strings.TrimSpace(raw)
		if len(line) < 3 || line[0] != '`' && line[0] != '~' {
			continue
		}
		k := 1
		for k < len(line) && line[k] == line[0] {
			k++
		}
		if k < 3 {
			continue
		}
		if marker == "" {
			marker = line[:k]
			lang = ""
			if fields := strings.Fields(line[k:]); len(fields) > 0 {
				lang = strings.ToLower(fields[0])
			}
			start = n + 1
			continue
		}
		if line[0] != marker[0] || k < len(marker) || k != len(line) {
			continue
		}
		marker = ""
		if index > 0 {
			index--
			continue
		}
		kind := lang
		if kind == "htm" {
			kind = "html"
		}
		if kind != "html" && kind != "svg" && kind != "mermaid" {
			break
		}
		code := strings.Join(lines[start:n], "\n")
		return ArtifactBlock{Kind: kind, Language: lang, Title: artifactTitle(kind, code), Code: code, LineCount: n - start, HasScript: scriptHint.MatchString(code)}, nil
	}
	return ArtifactBlock{}, ErrArtifact
}

// Display hint only; never a decision about whether markup is safe to execute.
var scriptHint = regexp.MustCompile(`(?i)<script|\bon[a-z]+\s*=`)
var diagramType = regexp.MustCompile(`(?m)^\s*(graph|flowchart|sequenceDiagram|classDiagram|stateDiagram(?:-v2)?|erDiagram|gantt|pie|mindmap|timeline|journey|gitGraph|quadrantChart|requirementDiagram|C4Context|sankey-beta|xychart-beta)\b`)

func artifactTitle(kind, code string) string {
	if kind == "mermaid" {
		if m := diagramType.FindStringSubmatch(code); m != nil {
			return m[1]
		}
		return "Mermaid 图表"
	}
	z := html.NewTokenizer(strings.NewReader(code))
	var tag, heading string
	var text strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			if heading != "" {
				return heading
			}
			if kind == "svg" {
				return "SVG 矢量图"
			}
			return "HTML 预览"
		case html.StartTagToken:
			name, _ := z.TagName()
			if tag == "" && (string(name) == "title" || string(name) == "h1" && kind == "html" && heading == "") {
				tag = string(name)
				text.Reset()
			}
		case html.TextToken:
			if tag != "" {
				text.Write(z.Text())
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if tag != "" && string(name) == tag {
				r := []rune(strings.Join(strings.Fields(text.String()), " "))
				if len(r) > 80 {
					r = r[:80]
				}
				if len(r) > 0 {
					if tag == "title" {
						return string(r)
					}
					heading = string(r)
				}
				tag = ""
			}
		}
	}
}
