package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUTF8TextBoundsNeverSplitRunes(t *testing.T) {
	value := strings.Repeat("á", 20) + "🙂" + strings.Repeat("ç", 20)
	for limit := 1; limit < len(value); limit++ {
		prefix := truncateUTF8Prefix(value, limit)
		suffix := truncateUTF8Suffix(value, limit)
		if !utf8.ValidString(prefix) {
			t.Fatalf("invalid prefix at %d: %q", limit, prefix)
		}
		if !utf8.ValidString(suffix) {
			t.Fatalf("invalid suffix at %d: %q", limit, suffix)
		}
		if len(prefix) > limit || len(suffix) > limit {
			t.Fatalf("bound exceeded at %d: prefix=%d suffix=%d", limit, len(prefix), len(suffix))
		}
		if !strings.HasPrefix(value, prefix) {
			t.Fatalf("prefix no longer matches source at %d", limit)
		}
		if !strings.HasSuffix(value, suffix) {
			t.Fatalf("suffix no longer matches source at %d", limit)
		}
	}
}

func TestUTF8TextBoundsHandleZeroAndASCII(t *testing.T) {
	if got := truncateUTF8Prefix("abcdef", 3); got != "abc" {
		t.Fatalf("prefix=%q", got)
	}
	if got := truncateUTF8Suffix("abcdef", 3); got != "def" {
		t.Fatalf("suffix=%q", got)
	}
	if truncateUTF8Prefix("abc", 0) != "" || truncateUTF8Suffix("abc", -1) != "" {
		t.Fatal("non-positive bound must return empty string")
	}
}
