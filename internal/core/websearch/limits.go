package websearch

import (
	"time"
	"unicode/utf8"
)

const (
	ResponseLimit        = 1 << 20
	FetchResponseLimit   = 2 << 20
	DefaultMaxResults    = 5
	MaxResultsCap        = 10
	MaxExcerptRunes      = 1200
	MaxFetchRunes        = 8000
	DefaultSearchTimeout = 30 * time.Second
	errorResponseLimit   = 64 << 10
)

var now = time.Now

func ClampMax(n int) int {
	if n <= 0 {
		return DefaultMaxResults
	}
	if n > MaxResultsCap {
		return MaxResultsCap
	}
	return n
}

func validRecency(r Recency) bool {
	switch r {
	case RecencyAny, RecencyDay, RecencyWeek, RecencyMonth, RecencyYear:
		return true
	}
	return false
}

func truncateRunes(s string, max int) string {
	if max < 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}
