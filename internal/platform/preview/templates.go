package preview

import (
	"encoding/json"
	"errors"
	"strings"
)

const mermaidURL = "https://preview.local.invalid/__cpa_preview__/mermaid.min.js"

func renderDocument(kind, source, theme string) (string, error) {
	bg, fg, grid, diagram := "#fff", "#222", "#ddd", "default"
	if theme == "dark" {
		bg, fg, grid, diagram = "#222", "#eee", "#333", "dark"
	} else if theme != "light" {
		return "", errors.New("unknown preview theme")
	}
	prefix := `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer">`
	switch kind {
	case "html":
		s := strings.ToLower(source)
		if strings.Contains(s, "<html") || strings.Contains(s, "<!doctype") {
			return source, nil
		}
		return prefix + source, nil
	case "svg":
		return prefix + `<style>html{color-scheme:` + theme + `;background:` + bg + `;background-image:repeating-conic-gradient(` + grid + ` 0 25%,transparent 0 50%);background-size:20px 20px}body{display:grid;min-height:100vh;margin:0;place-items:center}svg{max-width:100%;max-height:100vh}</style>` + source, nil
	case "mermaid":
		b, e := json.Marshal(source)
		if e != nil {
			return "", e
		}
		return prefix + `<style>body{color:` + fg + `;background:` + bg + `}pre{white-space:pre-wrap}</style><main></main><script type="application/json" id="source">` + string(b) + `</script><script src="` + mermaidURL + `"></script><script>(async()=>{const out=document.querySelector('main');try{mermaid.initialize({startOnLoad:false,securityLevel:'strict',theme:'` + diagram + `'});const {svg}=await mermaid.render('drawing',JSON.parse(document.querySelector('#source').textContent));out.innerHTML=svg}catch(e){const msg=document.createElement('pre');msg.textContent='Mermaid 渲染失败：'+String(e);out.replaceChildren(msg)}})();</script>`, nil
	default:
		return "", errors.New("unknown artifact kind")
	}
}
