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
