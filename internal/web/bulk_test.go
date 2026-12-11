package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// callsWith returns the fake runtime's calls that start with prefix.
func (e *env) callsWith(prefix string) []string {
	var out []string
	for _, c := range e.rt.Calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

var bulkButtonRe = regexp.MustCompile(`<button[^>]*data-bulk-action[^>]*>`)

// Every list table has a select-all box, a checkbox per row and its bulk
// buttons in the page head, disabled until a row is selected.
func TestBulkSelectionRendered(t *testing.T) {
	e := newEnv(t)
	e.login()
	for path, want := range map[string][]string{
		"/containers": {`data-bulk-all="containers"`, `name="id" value="c0ffee000001" data-bulk="containers"`,
			`hx-post="/bulk/containers/start"`, `hx-post="/bulk/containers/stop"`, `hx-post="/bulk/containers/restart"`},
		"/compose": {`data-bulk-all="compose"`, `name="project" value="shop" data-bulk="compose"`,
			`hx-post="/bulk/compose/start"`, `hx-post="/bulk/compose/stop"`, `hx-post="/bulk/compose/restart"`},
		"/images":   {`data-bulk-all="images"`, `name="ref" value="alpine:latest" data-bulk="images"`, `hx-post="/bulk/images/delete"`},
		"/volumes":  {`data-bulk-all="volumes"`, `name="volume" value="cache" data-bulk="volumes"`, `hx-post="/bulk/volumes/delete"`, `data-bulk-summary="volumes"`},
		"/networks": {`data-bulk-all="networks"`, `name="network" value="bridge" data-bulk="networks"`, `hx-post="/bulk/networks/delete"`},
	} {
		body := e.do("GET", path, nil).Body.String()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("GET %s misses %s", path, w)
			}
		}
		for _, b := range bulkButtonRe.FindAllString(body, -1) {
			if !strings.Contains(b, " disabled") {
				t.Errorf("GET %s: bulk button not disabled: %s", path, b)
			}
		}
	}
}

func TestBulkContainers(t *testing.T) {
	e := newEnv(t)
	e.login()
	all := url.Values{"id": {"c0ffee000001", "c0ffee000002", "c0ffee000003", "gone"}}
	// Start: only the stopped "job" is started.
	w := e.post("/bulk/containers/start", all, htmx)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="containers"`) {
		t.Fatalf("start = %d\n%s", w.Code, w.Body.String())
	}
	if got := e.callsWith("start "); !slices.Equal(got, []string{"start c0ffee000002"}) {
		t.Errorf("start calls = %v", got)
	}
	if a := e.activity(); !strings.Contains(a, "Container job started.") {
		t.Errorf("activity: %s", a)
	}
	// Stop: all three run now.
	e.rt.Calls = nil
	e.post("/bulk/containers/stop", all, htmx)
	if got := e.callsWith("stop "); len(got) != 3 {
		t.Errorf("stop calls = %v", got)
	}
	if a := e.activity(); !strings.Contains(a, "Stopped 3 containers") {
		t.Errorf("activity: %s", a)
	}
	// Restart on stopped containers does nothing and records nothing.
	e.rt.Calls = nil
	w = e.post("/bulk/containers/restart", all, htmx)
	if got := e.callsWith("restart "); len(got) != 0 || w.Header().Get("HX-Trigger") != "" {
		t.Errorf("restart calls = %v, trigger %q", got, w.Header().Get("HX-Trigger"))
	}
	if w := e.post("/bulk/containers/delete", all, htmx); w.Code != http.StatusNotFound {
		t.Errorf("delete = %d", w.Code)
	}
	if w := e.do("POST", "/bulk/containers/stop", all, htmx); w.Code != http.StatusForbidden {
		t.Errorf("without csrf = %d", w.Code)
	}
}

func TestBulkCompose(t *testing.T) {
	e := newEnv(t)
	e.login()
	sel := url.Values{"project": {"shop", "nope"}}
	// shop runs fully: start has nothing to do.
	w := e.post("/bulk/compose/start", sel, htmx)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="compose"`) || len(e.callsWith("compose ")) != 0 {
		t.Fatalf("start = %d %v\n%s", w.Code, e.rt.Calls, w.Body.String())
	}
	w = e.post("/bulk/compose/stop", sel, htmx)
	if w.Header().Get("HX-Trigger") != "activity-recorded" {
		t.Errorf("stop trigger = %q", w.Header().Get("HX-Trigger"))
	}
	e.jobs.Wait()
	e.post("/bulk/compose/restart", sel, htmx) // stopped: skipped
	e.post("/bulk/compose/start", sel, htmx)
	e.jobs.Wait()
	if got := e.callsWith("compose "); !slices.Equal(got, []string{"compose stop shop", "compose start shop"}) {
		t.Errorf("compose calls = %v", got)
	}
}

func TestBulkImageDelete(t *testing.T) {
	e := newEnv(t)
	e.login()
	w := e.post("/bulk/images/delete", url.Values{"ref": {"alpine:latest", "nginx:1.27", "postgres:16"}}, htmx)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="images"`) {
		t.Fatalf("delete = %d\n%s", w.Code, w.Body.String())
	}
	// nginx and postgres are used by running containers; alpine only by
	// the exited "job", so it is removed with force.
	got := e.callsWith("rmi ")
	if !slices.Equal(got, []string{"rmi alpine:latest force=true"}) {
		t.Errorf("remove calls = %v (all %v)", got, e.rt.Calls)
	}
}

func TestBulkVolumeDelete(t *testing.T) {
	e := newEnv(t)
	e.login()
	w := e.post("/bulk/volumes/delete", url.Values{"volume": {"data", "cache", "shop_dbdata"}}, htmx)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="volumes"`) {
		t.Fatalf("delete = %d\n%s", w.Code, w.Body.String())
	}
	if got := e.callsWith("rmv "); len(got) != 1 || !strings.Contains(got[0], "cache") {
		t.Errorf("remove calls = %v (all %v)", got, e.rt.Calls)
	}
	if a := e.activity(); !strings.Contains(a, "Volume cache deleted.") {
		t.Errorf("activity: %s", a)
	}
}

func TestBulkNetworkDelete(t *testing.T) {
	e := newEnv(t)
	e.login()
	w := e.post("/bulk/networks/delete", url.Values{"network": {"bridge", "host", "backend", "shop_default"}}, htmx)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="networks"`) {
		t.Fatalf("delete = %d\n%s", w.Code, w.Body.String())
	}
	if got := e.callsWith("rmn "); len(got) != 1 || !strings.Contains(got[0], "backend") {
		t.Errorf("remove calls = %v (all %v)", got, e.rt.Calls)
	}
}
