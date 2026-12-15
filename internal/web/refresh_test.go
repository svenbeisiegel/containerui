package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/svenbeisiegel/containerui/internal/runtime/fake"
)

// The app bar has the switch left of the user menu, on by default.
func TestAutoRefreshSwitch(t *testing.T) {
	e := newEnv(t)
	if strings.Contains(e.do("GET", "/login", nil).Body.String(), "data-auto-refresh") {
		t.Error("the sign-in page has nothing to refresh")
	}
	e.login()
	for _, p := range []string{"/", "/containers", "/system/usage"} {
		body := e.do("GET", p, nil).Body.String()
		sw := strings.Index(body, `role="switch" data-auto-refresh aria-label="Auto-refresh" autocomplete="off" checked>`)
		if sw < 0 || sw > strings.Index(body, `class="menu user-menu"`) {
			t.Errorf("%s: no auto-refresh switch before the user menu", p)
		}
		if !strings.Contains(body, " data-keep-alive>") {
			t.Errorf("%s does not keep the runtime alive", p)
		}
	}
}

// Page sections reload with the shared auto-refresh event, which the user
// can switch off, never with an interval of their own. Only what follows an
// action or feeds a small indicator polls.
func TestNoSectionPollsByItself(t *testing.T) {
	allowed := []string{
		"/recreated",              // a container being recreated
		"/partials/images",        // only while an update scan runs
		"/partials/activity",      // only while an action runs
		"/partials/toasts",        // how an action goes
		"/partials/events/unread", // the badge in the navigation
	}
	tag := regexp.MustCompile(`<[a-z]+\b[^<]*\bevery \d+m?s\b`)
	err := fs.WalkDir(assets, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
	next:
		for _, m := range tag.FindAllString(string(b), -1) {
			for _, a := range allowed {
				if strings.Contains(m, a) {
					continue next
				}
			}
			t.Errorf("%s polls by itself: %s", path, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	e := newEnv(t)
	e.login()
	for path, want := range map[string]string{
		"/partials/containers":   `hx-trigger="auto-refresh from:body, containers-changed from:body"`,
		"/partials/dashboard":    `hx-trigger="auto-refresh from:body"`,
		"/partials/system":       `hx-trigger="auto-refresh from:body"`,
		"/partials/compose":      `hx-trigger="auto-refresh from:body, compose-changed from:body"`,
		"/partials/compose/shop": `hx-trigger="auto-refresh from:body, compose-changed from:body"`,
		"/partials/activity":     `hx-trigger="auto-refresh from:body, activity-recorded from:body"`,
	} {
		if body := e.do("GET", path, nil).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s is missing %s", path, want)
		}
	}
}

func TestAliveWarmsRuntime(t *testing.T) {
	rt := &listCounter{Runtime: fake.NewSeeded()}
	e := newEnvWith(t, func(o *Options) { o.Runtime, o.WarmInterval = rt, time.Hour })
	if w := e.do("GET", "/partials/alive", nil, htmx); w.Code != http.StatusUnauthorized {
		t.Errorf("without a session = %d, want 401", w.Code)
	}
	if n := rt.n.Load(); n != 0 {
		t.Errorf("%d list calls without a session", n)
	}
	e.login()
	e.srv.warm.wait()
	e.srv.warm.mu.Lock()
	e.srv.warm.last = time.Time{}
	e.srv.warm.mu.Unlock()
	before := rt.n.Load()
	for range 3 {
		if w := e.do("GET", "/partials/alive", nil); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Fatalf("GET /partials/alive = %d %q, want an empty 204", w.Code, w.Body)
		}
		e.srv.warm.wait()
	}
	if n := rt.n.Load() - before; n != 1 {
		t.Errorf("list calls = %d, want 1 within the interval", n)
	}
}

// Only the dashboard counts as a viewer of the metrics.
func TestAliveMarksDashboardOpen(t *testing.T) {
	e := newEnv(t)
	e.login()
	m := e.srv.metrics
	if m == nil {
		t.Fatal("the fake runtime has no metrics sampler")
	}
	viewing := func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.viewing() }
	m.mu.Lock()
	m.lastTouch = time.Time{}
	m.mu.Unlock()
	e.do("GET", "/partials/alive", nil)
	if viewing() {
		t.Error("another page counts as an open dashboard")
	}
	e.do("GET", "/partials/alive?dashboard=1", nil)
	if !viewing() {
		t.Error("the open dashboard is not noticed")
	}
}
