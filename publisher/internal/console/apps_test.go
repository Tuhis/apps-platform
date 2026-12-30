package console_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Tuhis/apps-platform/publisher/internal/console"
	"github.com/Tuhis/apps-platform/publisher/internal/console/sample"
)

func TestANameTurnsNoWordsAround(t *testing.T) {
	text := render(t, &console.Apps{Say: console.Say{Text: []console.Phrase{{Name: sample.Awful, Text: " and"}, {Name: "דנה\u202e", Text: " are stopped."}}}})
	names := regexp.MustCompile(`<bdi class="name">([^<]*)</bdi>`).FindAllStringSubmatch(text, -1)
	if len(names) != 3 || names[2][1] != "דנה" { // the first is whose page it is
		t.Fatalf("%q", names)
	}
	for _, n := range names {
		if strings.ContainsAny(n[1], "\u200e\u200f\u061c\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069") {
			t.Errorf("%q", n[1])
		}
	}
}
