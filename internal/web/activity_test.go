package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/svenbeisiegel/containerui/internal/jobs"
)

// activity returns the list of the Activity tab.
func (e *env) activity() string {
	e.t.Helper()
	w := e.do("GET", "/partials/activity", nil, htmx)
	if w.Code != http.StatusOK {
		e.t.Fatalf("GET activity = %d", w.Code)
	}
	return w.Body.String()
}

// toasts polls the toasts of the session.
func (e *env) toasts() *httpResult {
	e.t.Helper()
	w := e.do("GET", "/partials/toasts", nil, htmx)
	if w.Code != http.StatusOK {
		e.t.Fatalf("GET toasts = %d", w.Code)
	}
	return &httpResult{Body: w.Body.String(), Trigger: w.Header().Get("HX-Trigger-After-Settle")}
}

type httpResult struct{ Body, Trigger string }

func toastCount(body string) int { return strings.Count(body, " data-toast data-status=") }

func TestActivityNoDrawer(t *testing.T) {
	e := newEnv(t)
	e.login()
	for _, path := range []string{
		"/compose", "/compose/shop", "/containers", "/containers/web", "/images", "/images/pull",
		"/volumes", "/volumes/data", "/networks", "/networks/bridge", "/", "/system",
	} {
		w := e.do("GET", path, nil)
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Errorf("GET %s = %d", path, w.Code)
			continue
		}
		if strings.Contains(body, "drawer") || strings.Contains(body, "output-handle") {
			t.Errorf("GET %s still renders the side bar", path)
		}
		if strings.Count(body, `id="toasts"`) != 1 || !strings.Contains(body, `hx-get="/partials/toasts"`) {
			t.Errorf("GET %s: no toast stack", path)
		}
		if !strings.Contains(body, `<span class="nav-label">System</span>`) || strings.Contains(body, `<span class="nav-label">Events</span>`) {
			t.Errorf("GET %s: the navigation should have System and no Events item", path)
		}
	}
	if w := e.do("GET", "/static/drawer.js", nil); w.Code != http.StatusNotFound {
		t.Errorf("drawer.js = %d", w.Code)
	}
}

func TestActivityPage(t *testing.T) {
	e := newEnv(t)
	e.login()
	body := e.do("GET", "/system/events", nil).Body.String()
	if !strings.Contains(body, "No recent events.") || !strings.Contains(body, `id="activity"`) || !strings.Contains(body, `<h1 class="sr-only">System events</h1>`) {
		t.Errorf("empty events page = %s", body)
	}
	if !strings.Contains(body, `<a href="/system/events" aria-current="page">Events</a>`) {
		t.Error("the Events tab is not current")
	}

	// Actions on other pages are listed, by kind and user.
	w := e.post("/volumes/prune", nil, htmx)
	if w.Header().Get("HX-Trigger") != "activity-recorded" {
		t.Errorf("prune trigger = %v", w.Header())
	}
	e.post("/networks/prune", nil, htmx)
	a := e.activity()
	for _, want := range []string{"Pruned unused volumes.", "Pruned unused networks.", "admin", `<span class="job-kind">Volume</span>`, `class="job succeeded"`} {
		if !strings.Contains(a, want) {
			t.Errorf("activity misses %q:\n%s", want, a)
		}
	}
	body = e.do("GET", "/system/events", nil).Body.String()
	if !strings.Contains(body, "Pruned unused volumes.") {
		t.Error("the page misses an entry")
	}
	// Every entry starts closed.
	if strings.Count(body, `<details class="job`) != 2 || strings.Contains(body, `" open>`) {
		t.Error("the entries do not all start closed")
	}

	// Clear hides the entries for this session until something new happens.
	if w := e.post("/activity/clear", nil, htmx); !strings.Contains(w.Body.String(), "No recent events.") {
		t.Errorf("clear: %s", w.Body.String())
	}
	mine, myCSRF := e.cookie, e.csrf
	e.cookie = nil
	e.login() // another session still sees them
	if a := e.activity(); !strings.Contains(a, "Pruned unused volumes.") {
		t.Errorf("other session lost the entries: %s", a)
	}
	e.cookie, e.csrf = mine, myCSRF
	e.post("/volumes/delete", url.Values{"name": {"cache"}}, htmx)
	if a := e.activity(); strings.Contains(a, "Pruned") || !strings.Contains(a, "Deleted volume cache.") {
		t.Errorf("after clear: %s", a)
	}

	// Without JavaScript, clear goes back to a page of this site.
	if w := e.post("/activity/clear", url.Values{"return": {"/images?x=1"}}); w.Header().Get("Location") != "/images?x=1" {
		t.Errorf("clear return = %v", w.Header())
	}
	if w := e.post("/activity/clear", url.Values{"return": {"//evil.example/"}}); w.Header().Get("Location") != "/system/events" {
		t.Errorf("foreign clear return = %v", w.Header())
	}
	if w := e.do("POST", "/activity/clear", url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("clear without csrf = %d", w.Code)
	}
}

func TestActivityContainerActions(t *testing.T) {
	e := newEnv(t)
	e.login()
	// The list gets its table without a flash bar; the toast answers.
	w := e.post("/containers/web/stop", url.Values{"name": {"web"}}, htmx)
	if w.Header().Get("HX-Trigger") != "activity-recorded" || strings.Contains(w.Body.String(), `class="flash`) {
		t.Errorf("stop = %v\n%s", w.Header(), w.Body.String())
	}
	if a := e.activity(); !strings.Contains(a, "stop web") || !strings.Contains(a, `<span class="job-kind">Container</span>`) {
		t.Errorf("after stop: %s", a)
	}
	// From the detail page: recorded, redirected without a trigger.
	if w := e.post("/containers/web/start", url.Values{"name": {"web"}, "view": {"detail"}}); w.Header().Get("HX-Trigger") != "" {
		t.Errorf("detail start trigger = %v", w.Header())
	}
	if a := e.activity(); !strings.Contains(a, "start web") {
		t.Errorf("after start: %s", a)
	}
	// A failed action is recorded as failed.
	e.post("/containers/nope/start", url.Values{"name": {"nope"}}, htmx)
	if a := e.activity(); !strings.Contains(a, "start nope") || !strings.Contains(a, `class="job failed"`) {
		t.Errorf("failed start: %s", a)
	}
	// Creating a container is recorded.
	e.post("/containers", url.Values{"image": {"alpine:latest"}, "name": {"made"}})
	if a := e.activity(); !strings.Contains(a, "create made") || !strings.Contains(a, "Container made created.") {
		t.Errorf("create: %s", a)
	}
}

func TestActivityCompose(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.toasts() // the session starts its toasts

	w := e.post("/compose/shop/stop", url.Values{"view": {"list"}}, htmx)
	if w.Header().Get("HX-Trigger") != "activity-recorded" {
		t.Errorf("stop trigger = %v", w.Header())
	}
	e.jobs.Wait()
	if a := e.activity(); !strings.Contains(a, "shop stop") || !strings.Contains(a, "succeeded") || !strings.Contains(a, `<span class="job-kind">Compose</span>`) {
		t.Errorf("after stop: %s", a)
	}
	// The poll that sees the job finished lets the compose views reload;
	// the toast stays for the next polls, without reloading again.
	if r := e.toasts(); toastCount(r.Body) != 1 || !strings.Contains(r.Body, "shop stop") || !strings.Contains(r.Trigger, "compose-changed") {
		t.Errorf("toast after stop = %q %s", r.Trigger, r.Body)
	}
	if r := e.toasts(); toastCount(r.Body) != 1 || r.Trigger != "" {
		t.Errorf("second poll = %q %s", r.Trigger, r.Body)
	}
}

func TestToasts(t *testing.T) {
	e := newEnv(t)
	// What began before the session is no toast, running or not.
	e.jobs.Record(volumeJobKind, "old", "admin", []string{"Old action."}, nil)
	early := e.jobs.Begin(volumeJobKind, "early", "admin")
	e.cookie = nil
	e.login()
	e.do("GET", "/containers", nil)
	early.Finish("Early done.", nil, nil)
	if r := e.toasts(); toastCount(r.Body) != 0 {
		t.Errorf("toasts after sign-in: %s", r.Body)
	}

	// A running action is a running toast; when it ends, the same toast
	// (by ID) shows how, with the time it stays.
	run := e.jobs.Begin(containerJobKind, "restart web", "admin")
	id := `id="toast-` + run.Job().ID + `"`
	r := e.toasts()
	if toastCount(r.Body) != 1 || !strings.Contains(r.Body, id) || !strings.Contains(r.Body, `data-status="running"`) ||
		!strings.Contains(r.Body, "Running…") || strings.Contains(r.Body, "data-left") ||
		!strings.Contains(r.Body, `data-toast-close`) || !strings.Contains(r.Body, `id="activity-running" class="nav-count" hx-swap-oob="true"`) {
		t.Errorf("running toast: %s", r.Body)
	}
	run.Finish("Container web restarted.", nil, nil)
	r = e.toasts()
	if toastCount(r.Body) != 1 || !strings.Contains(r.Body, id) || !strings.Contains(r.Body, `data-status="succeeded"`) ||
		!strings.Contains(r.Body, "Container web restarted.") || !strings.Contains(r.Body, `data-left="1`) {
		t.Errorf("finished toast: %s", r.Body)
	}

	// A failure is a toast too; other users' actions are not.
	e.post("/containers/nope/start", url.Values{"name": {"nope"}}, htmx)
	e.jobs.Record(volumeJobKind, "theirs", "bob", []string{"Their action."}, nil)
	r = e.toasts()
	if toastCount(r.Body) != 2 || !strings.Contains(r.Body, "toast failed") || strings.Contains(r.Body, "Their action.") {
		t.Errorf("toasts after failure: %s", r.Body)
	}

	// A background job shows its last line; the poll that sees it finish
	// reloads the images views.
	e.post("/images/pull", url.Values{"ref": {"alpine:3"}})
	e.jobs.Wait()
	r = e.toasts()
	if !strings.Contains(r.Body, "alpine:3") || !strings.Contains(r.Trigger, "containers-changed, images-changed") {
		t.Errorf("toast after pull = %q %s", r.Trigger, r.Body)
	}

	// A flood shows the newest few, oldest first.
	for i := 0; i < maxToasts+3; i++ {
		e.post("/volumes/prune", nil, htmx)
	}
	r = e.toasts()
	if n := toastCount(r.Body); n != maxToasts || strings.Contains(r.Body, "alpine:3") {
		t.Errorf("flood = %d toasts: %s", n, r.Body)
	}
	l := e.jobs.List(volumeJobKind)
	if first, last := strings.Index(r.Body, l[maxToasts-1].ID), strings.Index(r.Body, l[0].ID); first < 0 || last < first {
		t.Errorf("flood order: %s", r.Body)
	}
}

func TestToastLife(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.toasts()
	run := e.jobs.Begin(volumeJobKind, "backup data", "admin")
	e.post("/volumes/prune", nil, htmx)

	// Later: the finished toast is gone after toastLife, the running one
	// stays however long it runs.
	t.Cleanup(func() { toastClock = time.Now })
	toastClock = func() time.Time { return time.Now().Add(toastLife - time.Second) }
	if r := e.toasts(); toastCount(r.Body) != 2 || !strings.Contains(r.Body, `data-left="`) {
		t.Errorf("before the end of its life: %s", r.Body)
	}
	toastClock = func() time.Time { return time.Now().Add(toastLife + time.Second) }
	r := e.toasts()
	if toastCount(r.Body) != 1 || !strings.Contains(r.Body, run.Job().ID) {
		t.Errorf("after its life: %s", r.Body)
	}
	run.Finish("Downloaded.", nil, nil)
	toastClock = time.Now
	if r := e.toasts(); !strings.Contains(r.Body, "Downloaded.") || !strings.Contains(r.Body, `data-status="succeeded"`) {
		t.Errorf("finished long job: %s", r.Body)
	}
}

func TestActivityKeepsHistory(t *testing.T) {
	e := newEnv(t)
	e.login()
	for i := 0; i < jobs.MaxHistory+5; i++ {
		e.post("/volumes/prune", nil, htmx)
	}
	if n := strings.Count(e.activity(), `<details class="job`); n != jobs.MaxHistory {
		t.Errorf("activity lists %d entries, want %d", n, jobs.MaxHistory)
	}
}
