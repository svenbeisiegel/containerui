package web

import (
	"strings"
	"testing"
	"time"

	"github.com/svenbeisiegel/containerui/internal/runtime"
)

// The containers table shows the state and, with a health check, the health
// as tags under the name; it has no health or Up column, and Created carries
// the up status below the age.
func TestContainersTableLayout(t *testing.T) {
	e := newEnv(t)
	e.rt.AddContainer(runtime.Container{ID: "beef00000001", Name: "checked", Image: "nginx:1.27", State: runtime.StateRunning,
		Status: "Up 4 hours (healthy)", Created: time.Now().Add(-5 * time.Hour)})
	e.login()
	body := e.do("GET", "/containers", nil).Body.String()
	for _, s := range []string{
		`<span class="badge ok">running</span> <span class="badge ok">healthy</span>`,
		`<div class="muted small">Up 4 hours</div>`,
		`<div class="muted small">Up 2 hours</div>`,
		`<div class="muted small">Exited (0) 1 hour ago</div>`,
	} {
		if !strings.Contains(body, s) {
			t.Errorf("missing %q", s)
		}
	}
	for _, s := range []string{">none<", ">State<", ">Up<"} {
		if strings.Contains(body, s) {
			t.Errorf("unexpected %q", s)
		}
	}
}

// A container's detail page has four cards: State with every tag (a grey
// no-healthcheck one without a health check), Image, Created with the up
// status and Restart policy; no Health card.
func TestContainerDetailCards(t *testing.T) {
	e := newEnv(t)
	e.rt.AddContainer(runtime.Container{ID: "beef00000001", Name: "checked", Image: "nginx:1.27", State: runtime.StateRunning,
		Status: "Up 4 hours (healthy)", Created: time.Now().Add(-5 * time.Hour)})
	e.login()

	body := e.do("GET", "/containers/web", nil).Body.String()
	for _, s := range []string{
		`<span class="label">State</span>`, `<span class="label">Image</span>`,
		`<span class="label">Created</span>`, `<span class="label">Restart policy</span>`,
		`>no-healthcheck</span>`, `<span class="sub">Up 2 hours</span>`,
	} {
		if !strings.Contains(body, s) {
			t.Errorf("web: missing %q", s)
		}
	}
	if strings.Contains(body, `<span class="label">Health</span>`) {
		t.Error("web: unexpected Health card")
	}

	body = e.do("GET", "/containers/beef00000001", nil).Body.String()
	if !strings.Contains(body, `<span class="badge ok">healthy</span>`) || strings.Contains(body, "no-healthcheck") {
		t.Errorf("checked: want a healthy tag and no no-healthcheck tag")
	}
	if !strings.Contains(body, `<span class="sub">Up 4 hours</span>`) {
		t.Errorf("checked: Created card misses the up status")
	}
}
