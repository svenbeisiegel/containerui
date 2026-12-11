package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/svenbeisiegel/containerui/internal/events"
)

// newEventsEnv is a signed-in env with an event store holding three
// events: two of docker.service and one of the kernel.
func newEventsEnv(t *testing.T) (*env, *events.Store) {
	t.Helper()
	st, err := events.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	err = st.Add([]events.Event{
		{ID: "e1", Time: now.Add(-3 * time.Hour), Priority: 3, PriorityName: "err", Component: "docker.service", Identifier: "dockerd", Message: "failed to pull <image>"},
		{ID: "e2", Time: now.Add(-2 * time.Hour), Priority: 2, PriorityName: "crit", Component: "kernel", Identifier: "kernel", Message: "Out of memory: Killed process 1234"},
		{ID: "e3", Time: now.Add(-1 * time.Hour), Priority: 3, PriorityName: "err", Component: "docker.service", Message: "network error"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, func(o *Options) { o.Events = st })
	e.login()
	return e, st
}

func TestEventsHiddenWithoutStore(t *testing.T) {
	e := newEnv(t)
	e.login()
	// The Logs tab has only the system log, no host errors.
	body := e.do("GET", "/system/logs", nil).Body.String()
	if strings.Contains(body, "Host errors") || strings.Contains(body, `id="events"`) || !strings.Contains(body, "System Logs") {
		t.Error("the Logs tab should show the system log and no host errors")
	}
	if strings.Contains(body, `id="events-unread"`) {
		t.Error("the navigation shows an unread count without events")
	}
	if w := e.do("GET", "/partials/events", nil, htmx); w.Code != http.StatusNotFound {
		t.Errorf("GET /partials/events = %d", w.Code)
	}
}

func TestEventsPage(t *testing.T) {
	e, _ := newEventsEnv(t)
	body := e.do("GET", "/", nil).Body.String()
	if !strings.Contains(body, `<span class="nav-label">System</span><span id="events-unread"`) || !strings.Contains(body, `title="3 unread"`) {
		t.Errorf("navigation lacks the System link with 3 unread:\n%s", body)
	}
	if strings.Contains(body, `<span class="nav-label">Events</span>`) {
		t.Error("the navigation still has an Events item")
	}
	w := e.do("GET", "/system/logs", nil)
	body = w.Body.String()
	if w.Code != http.StatusOK || strings.Count(body, `<details class="event unread"`) != 3 {
		t.Fatalf("GET /system/logs = %d:\n%s", w.Code, body)
	}
	if !strings.Contains(body, "Host errors") || !strings.Contains(body, "System Logs") || strings.Index(body, "Host errors") > strings.Index(body, "System Logs") {
		t.Error("the Logs tab should show the host errors, then the system log")
	}
	if !strings.Contains(body, `action="/system/logs" hx-get="/system/logs"`) {
		t.Error("the filter does not load the Logs tab")
	}
	if strings.Index(body, "network error") > strings.Index(body, "failed to pull") {
		t.Error("events are not listed newest first")
	}
	if !strings.Contains(body, "failed to pull &lt;image&gt;") {
		t.Error("the message is not escaped")
	}
	if !strings.Contains(body, `<option value="docker.service" >docker.service (2, 2 unread)</option>`) {
		t.Errorf("component options missing:\n%s", body)
	}

	cases := []struct{ query, has, hasNot string }{
		{"component=kernel", "Out of memory", "network error"},
		{"q=PULL", "failed to pull", "Out of memory"},
		{"component=nope", "No events match the filter.", "network error"},
	}
	for _, c := range cases {
		body := e.do("GET", "/partials/events?"+c.query, nil, htmx).Body.String()
		if !strings.Contains(body, c.has) || strings.Contains(body, c.hasNot) {
			t.Errorf("%s: want %q and not %q:\n%s", c.query, c.has, c.hasNot, body)
		}
	}
}

func TestEventOpenMarksRead(t *testing.T) {
	e, st := newEventsEnv(t)
	if w := e.do("POST", "/events/e2/open", url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("open without CSRF token = %d", w.Code)
	}
	w := e.post("/events/e2/open", nil, htmx)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `<details class="event" id="event-e2" open`) || !strings.Contains(body, "by admin at") {
		t.Fatalf("open = %d:\n%s", w.Code, body)
	}
	if w.Header().Get("HX-Trigger") != "events-changed" {
		t.Error("opening did not announce the change")
	}
	if ev, _ := st.Get("e2"); ev.ReadBy != "admin" {
		t.Errorf("e2 not read: %+v", ev)
	}
	if body := e.do("GET", "/partials/events/unread", nil, htmx).Body.String(); !strings.Contains(body, `title="2 unread"`) {
		t.Errorf("unread badge: %s", body)
	}
	if w := e.post("/events/e2/open", nil, htmx); w.Header().Get("HX-Trigger") != "" {
		t.Error("opening a read event announced a change")
	}
	if w := e.post("/events/nope/open", nil, htmx); w.Code != http.StatusNotFound {
		t.Errorf("open unknown = %d", w.Code)
	}
}

func TestEventsMarkAllRead(t *testing.T) {
	e, st := newEventsEnv(t)
	w := e.post("/events/read", url.Values{"all": {"1"}, "component": {"docker.service"}}, htmx)
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, "2 events marked as read.") {
		t.Fatalf("mark all = %d:\n%s", w.Code, body)
	}
	if st.Unread() != 1 {
		t.Errorf("unread = %d, want 1 (the kernel event)", st.Unread())
	}
	w = e.post("/events/read", url.Values{"ids": {"e2"}}, htmx)
	if !strings.Contains(w.Body.String(), "1 event marked as read.") || st.Unread() != 0 {
		t.Errorf("mark by id: %d unread:\n%s", st.Unread(), w.Body.String())
	}
	if body := e.do("GET", "/", nil).Body.String(); regexp.MustCompile(`title="\d+ unread"`).MatchString(body) {
		t.Error("the navigation still shows an unread count")
	}
}

func TestEventMultiLine(t *testing.T) {
	e, st := newEventsEnv(t)
	at := time.Now().Add(-time.Minute)
	line := func(id string, after time.Duration, msg string) events.Event {
		return events.Event{ID: id, Time: at.Add(after), Priority: 3, PriorityName: "err", Component: "web",
			Identifier: "web", PID: 7, Message: msg}
	}
	_ = st.Add([]events.Event{
		line("m1", 0, "\nError: boom\n    at main (/app/index.js:1:1)"),
		line("m2", time.Millisecond, "other error"),
	}, at)
	body := e.do("GET", "/system/logs", nil).Body.String()
	if strings.Count(body, `<details class="event unread"`) != 5 || !strings.Contains(body, `<span class="event-text">Error: boom</span><span class="event-more">+1 line</span>`) ||
		!strings.Contains(body, `<span class="event-text">other error</span></span>`) || !strings.Contains(body, `<span class="event-component mono" title="web">web</span>`) {
		t.Fatalf("the entries are not one event each:\n%s", body)
	}
	if !strings.Contains(body, "\nError: boom\n    at main") {
		t.Error("the whole message is not in the details")
	}
}

// The System section has its tabs in the app bar: Info, System, Logs (with
// the unread count) and Events; the old addresses of the Events section
// redirect to the new tabs.
func TestSystemTabs(t *testing.T) {
	e, _ := newEventsEnv(t)
	for path, current := range map[string]string{
		"/system":        `<a href="/system" aria-current="page">Info</a>`,
		"/system/usage":  `<a href="/system/usage" aria-current="page">System</a>`,
		"/system/logs":   `<a href="/system/logs" aria-current="page">Logs <span class="badge bad" title="3 unread">3</span></a>`,
		"/system/events": `<a href="/system/events" aria-current="page">Events</a>`,
	} {
		body := e.do("GET", path, nil).Body.String()
		header := body[strings.Index(body, `<header class="appbar">`):strings.Index(body, "</header>")]
		if !strings.Contains(header, `<nav class="tabs appbar-tabs" aria-label="Sections">`) || !strings.Contains(header, current) {
			t.Errorf("GET %s: app bar tabs missing or wrong tab current:\n%s", path, header)
		}
		if strings.Count(header, `aria-current="page"`) != 1 {
			t.Errorf("GET %s: not exactly one current tab", path)
		}
		if !strings.Contains(body, `<a href="/system" aria-current="page">`) {
			t.Errorf("GET %s: the System navigation item is not current", path)
		}
		if n := strings.Count(body, "<h1"); n != 1 {
			t.Errorf("GET %s: %d h1 elements, want 1", path, n)
		}
	}
	// Other pages have no tabs.
	if strings.Contains(e.do("GET", "/containers", nil).Body.String(), "appbar-tabs") {
		t.Error("the containers page has tabs")
	}
	for from, to := range map[string]string{
		"/events":                  "/system/logs",
		"/events?component=kernel": "/system/logs?component=kernel",
		"/events/activity":         "/system/events",
	} {
		if w := e.do("GET", from, nil); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != to {
			t.Errorf("GET %s = %d → %q, want %s", from, w.Code, w.Header().Get("Location"), to)
		}
	}
	// Without JavaScript, marking events read goes back to the Logs tab.
	if w := e.post("/events/read", url.Values{"all": {"1"}, "component": {"kernel"}}); w.Header().Get("Location") != "/system/logs?component=kernel" {
		t.Errorf("mark read return = %v", w.Header())
	}
}

// Without host errors and system log there is no Logs tab.
func TestSystemTabsWithoutLogs(t *testing.T) {
	e := newEnv(t)
	// Options.HostLog nil means the platform's system log, which Linux and
	// Windows have: take it away after New.
	e.srv.hostlog = nil
	e.login()
	body := e.do("GET", "/system", nil).Body.String()
	if strings.Contains(body, `href="/system/logs"`) || !strings.Contains(body, `href="/system/events"`) {
		t.Error("the tabs should leave out Logs and keep Events")
	}
	if w := e.do("GET", "/system/logs", nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /system/logs = %d", w.Code)
	}
}
