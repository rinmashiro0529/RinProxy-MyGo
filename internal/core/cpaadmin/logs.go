package cpaadmin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"cpa-quota-mygo/internal/core/domain"
)

const ErrorLogMaxBytes = 2 << 20

type metadataOnlyError struct{}

func (metadataOnlyError) Error() string { return "remote_metadata_only" }
func (metadataOnlyError) Unwrap() error {
	return &domain.CPAError{Kind: domain.RequestRejected, Layer: domain.Local}
}

// ErrMetadataOnly is returned when detail log body endpoints are blocked under
// the 3B remote Metadata-Only policy.
var ErrMetadataOnly error = metadataOnlyError{}

func isDetailBodyRoute(route string) bool {
	return route == "observability/logs/errors/:name" || route == "observability/logs/requests/:id"
}

var timestamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d{1,9})?(?:Z|[+-]\d{2}:\d{2})?$`)
var stampPrefix = regexp.MustCompile(`^\[?(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d{1,9})?(?:Z|[+-]\d{2}:\d{2})?)`)
var logLevel = regexp.MustCompile(`(?i)(?:\[\s*|\blevel=)(trace|debug|info|warn|warning|error|fatal|panic)\b`)
var requestStatus = regexp.MustCompile(`\|\s*([1-5]\d\d)\s*\|`)
var publicRoute = regexp.MustCompile(`^/(?:v1/(?:chat/completions|responses|messages|models|embeddings|images/generations)|healthz?)$`)

func diagnosticPath(s string) string {
	u, e := url.Parse(s)
	if e == nil && (publicRoute.MatchString(u.Path) || strings.HasPrefix(u.Path, "/v8/management/") && allowedRead(strings.TrimPrefix(u.Path, "/v8/management/"))) {
		return u.Path
	}
	return mask
}

// Preserve structured diagnostics; do not echo arbitrary positional fields (a
// bare short client key has no recognizable shape). For credential assignments
// redact the rest of the field/line, including quoted values and cookie tails.
var secretAssignment = regexp.MustCompile(`(?i)["']?(?:[\w.-]*(?:api[-_]?key|token|secret|password|cookie|authorization|credential|passphrase|private[-_]?key)[\w.-]*)["']?\s*[:=].*$|\b(?:bearer|basic|token)\s+.+$`)

// Collect labelled free-text secrets before projecting sibling messages. The
// document broker already handles structured fields, URL userinfo and the key
// used for the request; log lines can also echo one another's bearer values.
var logCredentials = regexp.MustCompile(`(?i)(?:\b(?:bearer|basic|token)\s+|[\w.-]*(?:api[-_]?key|token|secret|password|cookie|authorization|credential|passphrase|private[-_]?key)[\w.-]*["']?\s*[:=]\s*)("(?:[^"\\]|\\.)*"|'[^']*'|[^\s"',;]+)`)

func logEchoBroker(lines []any) (broker, error) {
	var secrets []string
	remember := func(s string) {
		if s != "" {
			secrets = append(secrets, s)
		}
	}
	for _, v := range lines {
		s, ok := v.(string)
		if !ok {
			return broker{}, errInvalid
		}
		for _, match := range logCredentials.FindAllStringSubmatch(s, -1) {
			val := strings.Trim(match[1], `"'`)
			if unquoted, e := strconv.Unquote(match[1]); e == nil {
				val = unquoted
			}
			remember(val)
			for _, word := range strings.FieldsFunc(val, func(r rune) bool { return r == ' ' || r == ';' || r == '\t' }) {
				if _, tail, ok := strings.Cut(word, "="); ok {
					remember(tail)
				} else if !strings.EqualFold(word, "Bearer") && !strings.EqualFold(word, "Token") && !strings.EqualFold(word, "Basic") {
					remember(word)
				}
			}
			if len(secrets) > 16384 {
				return broker{}, errInvalid
			}
		}
	}
	return newBroker(nil, secrets...)
}

var diagnosticField = regexp.MustCompile(`(?:^|\s)((?:msg|provider|status|method|level|time|path|auth_index)=(?:"(?:[^"\\]|\\.)*"|[^\s"\\]+))`)

func (b broker) logLine(s string) string {
	if len(s) > 4096 || strings.ContainsAny(s, "\r\n\x00") || strings.Contains(s, "-----BEGIN") {
		return mask
	}
	s = b.replace.Replace(s)
	s = secretAssignment.ReplaceAllString(s, mask)
	var fields []string
	for _, m := range diagnosticField.FindAllStringSubmatch(s, -1) {
		f := m[1]
		if strings.HasPrefix(f, "path=") {
			f = "path=" + diagnosticPath(strings.Trim(f[5:], `"`))
		}
		fields = append(fields, b.text(f))
	}
	if len(fields) > 0 {
		r := []rune(strings.Join(fields, " "))
		return string(r[:min(512, len(r))])
	}

	parts := []string{}
	if m := stampPrefix.FindStringSubmatch(s); m != nil {
		parts = append(parts, m[1])
	}
	if m := logLevel.FindStringSubmatch(s); m != nil {
		parts = append(parts, strings.ToUpper(m[1]))
	}
	if m := requestStatus.FindStringSubmatch(s); m != nil {
		parts = append(parts, m[1])
	}
	for _, token := range strings.Fields(s) {
		if strings.HasPrefix(strings.TrimLeft(token, "\""), "/") {
			if p := diagnosticPath(strings.Trim(token, "\"")); p != mask {
				parts = append(parts, p)
				break
			}
		}
	}
	parts = append(parts, mask)
	return strings.Join(parts, " ")
}

// The wire cursor is base64(JSON). Rebuild its exact schema rather than pass
// arbitrary base64 data (including unexpected secret fields) through IPC.
type cursorWire struct {
	Version     int    `json:"v"`
	File        string `json:"file"`
	Offset      int64  `json:"offset"`
	Size        int64  `json:"size"`
	ModTime     int64  `json:"modTime"`
	ModTimeNano int64  `json:"modTimeUnixNano,omitempty"`
	Latest      int64  `json:"latestTimestamp"`
	Fingerprint string `json:"fingerprint"`
}

var logFilename = regexp.MustCompile(`^(?:main\.log(?:\.[0-9]{1,18})?|main-[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2}(?:\.[0-9]{1,9})?\.log(?:\.gz)?)$`)

func safeCursor(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if len(s) > 2048 {
		return "", errInvalid
	}
	raw, e := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	var v cursorWire
	if e != nil || json.Unmarshal(raw, &v) != nil || v.Version != 1 || !logFilename.MatchString(v.File) || safeText(v.File) != v.File || v.Offset < 0 || v.Size < 0 {
		return "", errInvalid
	}
	f, e := base64.RawURLEncoding.DecodeString(v.Fingerprint)
	if e != nil || len(f) != 12 {
		return "", errInvalid
	}
	b, e := json.Marshal(v)
	if e != nil {
		return "", errInvalid
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func (c *Client) Logs(ctx context.Context, cursor string, after int64, limit int) (LogsPage, error) {
	if after < 0 || limit < 1 || limit > 2000 {
		return LogsPage{}, errArgument
	}
	cur, e := safeCursor(cursor)
	if e != nil {
		return LogsPage{}, errArgument
	}
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cur != "" {
		q.Set("cursor", cur)
	}
	if after != 0 {
		q.Set("after", strconv.FormatInt(after, 10))
	}
	r, e := c.document(ctx, "observability/logs", "", q)
	if e != nil {
		return LogsPage{}, e
	}
	m := r.root
	var d LogsPage
	if e := project(folded(r.b.fields(m, "line-count", "latest-timestamp", "cursor-reset")), &d); e != nil {
		return LogsPage{}, e
	}
	d.NextCursor, e = safeCursor(str(m["next-cursor"]))
	if e != nil {
		return LogsPage{}, e
	}
	if arr(m["lines"]) == nil {
		return LogsPage{}, errInvalid
	}
	echoes, e := logEchoBroker(arr(m["lines"]))
	if e != nil {
		return LogsPage{}, e
	}
	d.Lines = []string{}
	for _, v := range arr(m["lines"]) {
		s, ok := v.(string)
		if !ok {
			return LogsPage{}, errInvalid
		}
		d.Lines = append(d.Lines, r.b.logLine(echoes.replace.Replace(s)))
	}
	return d, nil
}
func (c *Client) ErrorLogs(ctx context.Context) ([]ErrorLogFile, error) {
	r, e := c.document(ctx, "observability/logs/errors", "", nil)
	if e != nil {
		return nil, e
	}
	rows, e := r.list("files")
	if e != nil {
		return nil, e
	}
	out := make([]ErrorLogFile, 0, len(rows))
	for _, m := range rows {
		var d ErrorLogFile
		if e := project(r.b.fields(m, "name", "size", "modified"), &d); e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, nil
}
func (c *Client) ErrorLog(ctx context.Context, name string) (ErrorLogDiagnosis, error) {
	if c.MetadataOnly() {
		return ErrorLogDiagnosis{}, ErrMetadataOnly
	}
	return c.diagnose(ctx, "observability/logs/errors/:name", name)
}
func (c *Client) RequestLog(ctx context.Context, id string) (ErrorLogDiagnosis, error) {
	if c.MetadataOnly() {
		return ErrorLogDiagnosis{}, ErrMetadataOnly
	}
	return c.diagnose(ctx, "observability/logs/requests/:id", id)
}
func (c *Client) diagnose(ctx context.Context, route, id string) (ErrorLogDiagnosis, error) {
	if c.MetadataOnly() {
		return ErrorLogDiagnosis{}, ErrMetadataOnly
	}
	body, e := c.read(ctx, route, id, nil, ErrorLogMaxBytes, true)
	if e != nil {
		return ErrorLogDiagnosis{}, e
	}
	return parseDiagnosis(body), nil
}

var version = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

func sanitizeVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 64 || !version.MatchString(s) {
		return ""
	}
	return s
}

func parseDiagnosis(body []byte) ErrorLogDiagnosis {
	d := ErrorLogDiagnosis{RequestInfo: map[string]string{}, Headers: map[string]string{}, Truncated: len(body) > ErrorLogMaxBytes}
	body = body[:min(len(body), ErrorLogMaxBytes)]
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 4096), 128<<10)
	section := "start"
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if strings.HasPrefix(line, "=== ") {
			switch {
			case line == "=== REQUEST INFO ===" && section == "start":
				section = "info"
			case line == "=== HEADERS ===" && section == "info":
				section = "headers"
			case line == "=== RESPONSE ===" || strings.HasPrefix(line, "=== API RESPONSE"):
				section = "status"
			default:
				section = "skip"
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch section {
		case "info":
			switch k {
			case "Version":
				if version.MatchString(v) {
					d.RequestInfo[k] = v
				}
			case "URL":
				d.RequestInfo[k] = diagnosticPath(v)
			case "Method":
				if strings.Contains(" GET POST PUT PATCH DELETE HEAD OPTIONS ", " "+v+" ") && !strings.Contains(v, " ") {
					d.RequestInfo[k] = v
				}
			case "Timestamp":
				if timestamp.MatchString(v) {
					d.RequestInfo[k] = v
				}
			case "Downstream Transport", "Upstream Transport":
				switch v {
				case "http", "https", "websocket", "ws", "sse":
					d.RequestInfo[k] = v
				}
			}
		case "headers":
			if headerName.MatchString(k) && safeText(k) == k && len(d.Headers) < 128 {
				value := mask
				if norm(k) == "authorization" || norm(k) == "proxyauthorization" {
					value = scheme(v)
				}
				d.Headers[k] = value
			}
		case "status":
			if k == "Status" || k == "HTTP Status" {
				if n, e := strconv.Atoi(v); e == nil && n >= 100 && n <= 599 {
					d.Status = n
					d.ErrorSummary = http.StatusText(n)
				}
			}
		}
	}
	if sc.Err() != nil {
		d.Truncated = true
	}
	return d
}
