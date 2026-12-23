package handlers

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTranslationChunks(t *testing.T) {
	text := strings.Repeat("a sentence. ", 412) + strings.Repeat("测", 1500)
	chunks := translationChunks("\n" + text + "\n\n" + strings.Repeat("paragraph\n", 30))
	var all []string
	for _, chunk := range chunks {
		s := strings.Join(chunk, "")
		if !utf8.ValidString(s) || len(s) > 2400 || len(chunk) > 24 {
			t.Fatal("invalid chunk")
		}
		all = append(all, chunk...)
	}
	if strings.ReplaceAll(strings.Join(all, ""), " ", "") != strings.ReplaceAll(text, " ", "")+strings.Repeat("paragraph", 30) {
		t.Fatal("lost source content")
	}
}
func TestTranslationAlignment(t *testing.T) {
	for _, bad := range []string{`["a"]`, `["a"," "]`, `["a",null]`, `["a","b","c"]`} {
		if _, err := decodeTranslation(bad, 2); err == nil {
			t.Fatal(bad)
		}
	}
	if out, err := decodeTranslation(`["一","二"]`, 2); err != nil || out[1] != "二" {
		t.Fatal(out, err)
	}
}
func TestTranslationSource(t *testing.T) {
	a := articleDetail{Thread: &articleThread{Comments: []articleThreadComment{{Content: "comment"}}}, External: &articleExternalContent{Content: "external", Truncated: true}}
	if s, cut := translationSource(a); s != "external" || !cut {
		t.Fatal(s)
	}
	a.Thread.FullContent = "post"
	if s, cut := translationSource(a); s != "post" || cut {
		t.Fatal(s)
	}
}
