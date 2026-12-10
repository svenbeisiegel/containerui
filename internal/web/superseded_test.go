package web

import (
	"strings"
	"testing"
)

// The seeded "legacy" container runs nginx's old image, which only its
// digest ties to the repository: the images list shows it as superseded,
// the container list and detail page by repo@digest.
func TestSupersededImage(t *testing.T) {
	const (
		digest = "sha256:1f2e3d4c5b6a79880716253443526170819a2b3c4d5e6f708192a3b4c5d69c8b7"
		ref    = "nginx@" + digest
	)
	e := newEnv(t)
	e.login()
	for path, want := range map[string][]string{
		"/images": {
			`href="/images/` + ref + `"`,
			`<span title="` + digest + `">@sha256:1f2e3…9c8b7</span>`,
			`>superseded</span>`,
			`Now: 1.27 → bbb222`,
		},
		"/containers": {`<span title="` + ref + `">nginx@sha256:1f2e3…9c8b7</span>`},
		"/containers/c0ffee000003": {
			`<a href="/images/` + ref + `">` + ref + `</a>`,
			`image ID sha256:ddd444`,
		},
		"/images/" + ref: {ref, `>superseded</span>`, `href="/containers/c0ffee000003"`},
	} {
		w := e.do("GET", path, nil)
		if w.Code != 200 {
			t.Errorf("GET %s = %d", path, w.Code)
			continue
		}
		for _, s := range want {
			if !strings.Contains(w.Body.String(), s) {
				t.Errorf("GET %s: missing %q", path, s)
			}
		}
	}
	// It is in use, so not marked unused.
	body := e.do("GET", "/images", nil).Body.String()
	row := body[strings.Index(body, `href="/images/`+ref+`"`):]
	row = row[:strings.Index(row, "</tr>")]
	if !strings.Contains(row, ">used</span>") {
		t.Errorf("superseded image not marked used:\n%s", row)
	}
}

func TestShortDigest(t *testing.T) {
	for in, want := range map[string]string{
		"sha256:1f2e3d4c5b6a79880716253443526170819a2b3c4d5e6f708192a3b4c5d69c8b7": "sha256:1f2e3…9c8b7",
		"sha256:d2":        "sha256:d2",
		"abcdef0123456789": "abcde…56789",
	} {
		if got := shortDigest(in); got != want {
			t.Errorf("shortDigest(%q) = %q; want %q", in, got, want)
		}
	}
	if got := shortRef("nginx@sha256:1f2e3d4c5b6a79880716253443526170819a2b3c4d5e6f708192a3b4c5d69c8b7"); got != "nginx@sha256:1f2e3…9c8b7" {
		t.Errorf("shortRef = %q", got)
	}
	if got := shortRef("nginx:1.27"); got != "nginx:1.27" {
		t.Errorf("shortRef(tag) = %q", got)
	}
}
