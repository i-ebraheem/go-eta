package eta_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// flatten drops indentation and tabs, which the README does not keep.
func flatten(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.Join(lines, "\n")
}

// The README's marked snippets are copies of compiled examples.
func TestReadmeSnippets(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(readme), "\r\n", "\n")
	blocks := regexp.MustCompile("(?s)<!-- from: (\\S+) -->\n```go\n(.*?)\n```").FindAllStringSubmatch(text, -1)
	if len(blocks) != 3 {
		t.Fatalf("%d marked snippets", len(blocks))
	}
	for _, b := range blocks {
		source, err := os.ReadFile(b[1])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(flatten(strings.ReplaceAll(string(source), "\r\n", "\n")), flatten(b[2])) {
			t.Errorf("the snippet from %s no longer matches it", b[1])
		}
	}
}
