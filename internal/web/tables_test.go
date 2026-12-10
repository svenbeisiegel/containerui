package web

import (
	"regexp"
	"strings"
	"testing"
)

// Every list table puts the name on line 1 and its tags on line 2, a tag
// line that is there even without tags so that all rows have one height.
func TestListTablesNameAndTags(t *testing.T) {
	e := newEnv(t)
	e.login()
	for path, want := range map[string][]string{
		"/containers": {`<a href="/containers/c0ffee000001">web</a></div>`},
		"/images":     {`<span class="narrow-only">nginx</span></a></div>`, `<div class="row-tags"><span class="badge ok wide-only" title="In use by 1 container(s)">used</span>`},
		"/volumes":    {`<a href="/volumes/data" title="data">data</a></div>`, `<div class="row-tags"><span class="badge ok wide-only"`},
		"/networks":   {`<a href="/networks/bridge">bridge</a></div>`, `<div class="row-tags"><span class="badge info wide-only" title="Created by the runtime">built-in</span></div>`},
		"/compose":    {`<a href="/compose/shop">shop</a></div>`, `<div class="row-tags"><span class="badge ok">running</span>`, `<div class="muted small">2/2 running</div>`},
	} {
		body := e.do("GET", path, nil).Body.String()
		if n := strings.Count(body, `<td class="name-cell`); n == 0 || n != strings.Count(body, `<div class="row-tags">`) {
			t.Errorf("GET %s: %d name cells, %d tag lines", path, n, strings.Count(body, `<div class="row-tags">`))
		}
		for _, s := range want {
			if !strings.Contains(body, s) {
				t.Errorf("GET %s: missing %q", path, s)
			}
		}
	}
	// A network without tags still gets its (empty) tag line. The pattern
	// spans a line break, so it allows any whitespace: a Windows checkout
	// gives the templates CRLF line endings.
	emptyTags := regexp.MustCompile(`<a href="/networks/backend">backend</a></div>\s*<div class="row-tags"></div>`)
	if body := e.do("GET", "/networks", nil).Body.String(); !emptyTags.MatchString(body) {
		t.Error("GET /networks: backend has no empty tag line")
	}
	if body := e.do("GET", "/compose", nil).Body.String(); strings.Contains(body, "<th>Status</th>") {
		t.Error("compose table still has a Status column")
	}
}
