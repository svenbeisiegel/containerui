package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// The signed-in layout: a sidebar with the current page marked, the user
// menu with the theme switch and sign-out, and the in-app dialog.
func TestLayoutSidebarAndDialog(t *testing.T) {
	e := newEnv(t)
	e.login()
	body := e.do("GET", "/containers", nil).Body.String()
	for _, want := range []string{
		`<aside class="sidebar" id="sidebar">`,
		`<a href="/containers" aria-current="page">`,
		`<span class="nav-label">Containers</span>`,
		`data-sidebar-collapse`, `data-sidebar-open`,
		`<details class="menu user-menu">`,
		`role="radiogroup" aria-label="Theme"`,
		`action="/logout"`,
		`<dialog id="cui-dialog"`, `data-dialog-ok`, `data-dialog-cancel`,
		`<dialog id="cui-sheet" class="dialog sheet"`, `data-sheet-body`,
		`<script src="/static/ui.js" defer></script>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/containers is missing %q", want)
		}
	}
	if strings.Count(body, `aria-current="page"`) != 1 {
		t.Errorf("want exactly one current navigation item, got %d", strings.Count(body, `aria-current="page"`))
	}
	if strings.Contains(body, `class="topbar"`) {
		t.Error("the old top bar is still rendered")
	}
}

// Every input with a pattern explains it: ui.js shows data-error instead
// of the browser's generic "match the requested format" bubble.
func TestPatternInputsHaveErrorText(t *testing.T) {
	input := regexp.MustCompile(`<input\b[^>]*\bpattern="[^>]*>`)
	err := fs.WalkDir(assets, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		for _, tag := range input.FindAllString(string(b), -1) {
			if !strings.Contains(tag, `data-error="`) {
				t.Errorf("%s: pattern input without data-error: %s", path, tag)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The app's own scripts never open a native browser popup: confirmations,
// alerts and the leave-page question use the in-app dialog (ui.js).
func TestNoNativePopupsInScripts(t *testing.T) {
	bad := []*regexp.Regexp{
		regexp.MustCompile(`window\.(confirm|alert|prompt)\s*\(`),
		regexp.MustCompile(`(^|[^.\w$])(confirm|alert|prompt)\s*\(`),
		regexp.MustCompile(`beforeunload`),
	}
	entries, err := fs.ReadDir(assets, "static")
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".js") || name == "htmx.min.js" {
			continue // vendor/ and htmx are third-party; htmx:confirm is handled in ui.js
		}
		b, err := fs.ReadFile(assets, "static/"+name)
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range bad {
			if m := re.Find(b); m != nil {
				t.Errorf("static/%s uses a native popup: %q", name, m)
			}
		}
	}
}

func TestBundledFont(t *testing.T) {
	e := newEnv(t)
	w := e.do("GET", "/static/fonts/InterVariable.woff2", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "font/woff2" {
		t.Fatalf("font: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	css := e.do("GET", "/static/app.css", nil).Body.String()
	if !strings.Contains(css, `src: url("/static/fonts/InterVariable.woff2") format("woff2")`) {
		t.Error("app.css does not load the bundled font")
	}
}
