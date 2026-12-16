package web

import (
	"fmt"
	"github.com/svenbeisiegel/containerui/internal/volbackup"
	"html/template"
	"strings"
	"time"

	"github.com/svenbeisiegel/containerui/internal/compose"
	"github.com/svenbeisiegel/containerui/internal/registry"
	"github.com/svenbeisiegel/containerui/internal/runtime"
)

var funcs = template.FuncMap{
	"shortID":     shortID,
	"shortDigest": shortDigest,
	"shortRef":    shortRef,
	"hasErrors":   compose.HasErrors,
	"ago":         ago,
	"join":        strings.Join,
	"inc":         func(i int) int { return i + 1 },
	"runClass":    runClass,
	"health":      health,
	"healthClass": healthClass,
	"upStatus":    upStatus,
	"stateClass": func(s runtime.State) string {
		switch s {
		case runtime.StateRunning:
			return "ok"
		case runtime.StatePaused:
			return "info"
		case runtime.StateRestarting, runtime.StateCreated:
			return "warn"
		case runtime.StateDead:
			return "bad"
		}
		return "muted"
	},
	"dict": func(kv ...any) (map[string]any, error) {
		if len(kv)%2 != 0 {
			return nil, fmt.Errorf("dict: odd number of arguments")
		}
		m := make(map[string]any, len(kv)/2)
		for i := 0; i < len(kv); i += 2 {
			k, ok := kv[i].(string)
			if !ok {
				return nil, fmt.Errorf("dict: key %v is not a string", kv[i])
			}
			m[k] = kv[i+1]
		}
		return m, nil
	},
	"bytes": humanBytes,
	// pct is used as a percentage of total, 0–100; percent formats one.
	"pct":     usagePct,
	"percent": formatPercent,
	// usageClass colors a usage bar: warn from 80%, bad from 90%.
	"usageClass": func(p float64) string {
		switch {
		case p >= 90:
			return "bad"
		case p >= 80:
			return "warn"
		}
		return ""
	},
	// ghz formats a clock in MHz: "3.60 GHz".
	"ghz": func(mhz int) string { return fmt.Sprintf("%.2f GHz", float64(mhz)/1000) },
	// imageName is the last path part of an image repository ("app" of
	// "ghcr.io/org/app"), imageRef splits a reference into its parts.
	"imageName": imageName,
	"imageRef":  imageRef,
	// splitPorts splits a runtime's port summary ("a, b") into entries.
	"splitPorts": func(s string) []string { return strings.Split(s, ", ") },
	"size":       volbackup.FormatBytes,
	"duration":   humanDuration,
	// Kubernetes mode: the page of an object, a quantity for display and
	// a compact age (5m, 3h, 11d) like kubectl's.
	"kubeLink": kubeLink,
	"quantity": quantity,
	"age":      kubeAge,
	"datetime": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
}

// shortID shortens a container/image ID to 12 characters, dropping the
// digest algorithm prefix.
func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// shortDigest shortens a digest or image ID to the first and last five
// characters of its hash: "sha256:1f2e3…9c8b7".
func shortDigest(d string) string {
	algo, hash, ok := strings.Cut(d, ":")
	if !ok {
		algo, hash = "", d
	}
	if len(hash) > 12 {
		hash = hash[:5] + "…" + hash[len(hash)-5:]
	}
	if algo == "" {
		return hash
	}
	return algo + ":" + hash
}

// shortRef shortens the digest of a "repo@sha256:…" reference; any other
// reference is returned as it is.
func shortRef(ref string) string {
	if repo, d, ok := strings.Cut(ref, "@"); ok {
		return repo + "@" + shortDigest(d)
	}
	return ref
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "–"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute") + " ago"
	case d < 48*time.Hour:
		return plural(int(d.Hours()), "hour") + " ago"
	case d < 14*24*time.Hour:
		return plural(int(d.Hours()/24), "day") + " ago"
	case d < 60*24*time.Hour:
		return plural(int(d.Hours()/24/7), "week") + " ago"
	case d < 730*24*time.Hour:
		return plural(int(d.Hours()/24/30), "month") + " ago"
	}
	return plural(int(d.Hours()/24/365), "year") + " ago"
}

// kubeAge is the time since t, compact: "45s", "12m", "5h", "11d", "2y".
func kubeAge(t time.Time) string {
	if t.IsZero() {
		return "–"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 0))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 730*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return fmt.Sprintf("%dy", int(d.Hours()/24/365))
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// humanBytes formats n with binary units: "15.5 GiB".
// usagePct is used as a percentage of total, clamped to 0–100; 0 if total is 0.
func usagePct(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return min(float64(used)/float64(total)*100, 100)
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// humanDuration formats a long duration coarsely: "11 days 2 hours",
// "3 hours 5 minutes", "42 minutes".
func humanDuration(d time.Duration) string {
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	// The second unit is left out when it is zero: "6 hours".
	pair := func(n int, unit string, m int, sub string) string {
		if m == 0 {
			return plural(n, unit)
		}
		return plural(n, unit) + " " + plural(m, sub)
	}
	switch {
	case days > 0:
		return pair(days, "day", hours, "hour")
	case hours > 0:
		return pair(hours, "hour", mins, "minute")
	}
	return plural(mins, "minute")
}

func imageName(repo string) string {
	return repo[strings.LastIndex(repo, "/")+1:]
}

// imageRefParts is a reference split for the image detail page.
type imageRefParts struct {
	Registry  string // docker.io, ghcr.io, …
	Namespace string // the folder(s) before the name: library, org/team; may be empty
	Name      string
}

func imageRef(ref string) imageRefParts {
	r, err := registry.ParseRef(ref)
	if err != nil {
		return imageRefParts{Name: imageName(ref)}
	}
	p := imageRefParts{Registry: r.Registry, Name: imageName(r.Repository)}
	if i := strings.LastIndex(r.Repository, "/"); i >= 0 {
		p.Namespace = r.Repository[:i]
	}
	return p
}

// runClass colors a container's run-state tag in the containers table:
// running green, stopped red, restarting yellow, everything else grey.
func runClass(s runtime.State) string {
	switch s {
	case runtime.StateRunning:
		return "ok"
	case runtime.StateExited:
		return "bad"
	case runtime.StateRestarting:
		return "warn"
	}
	return ""
}

// health reads the health state from a runtime's status text, which Docker
// and Podman suffix with "(healthy)", "(unhealthy)" or "(health: starting)":
// healthy, unhealthy, starting or none.
func health(status string) string {
	switch {
	case strings.Contains(status, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(status, "(healthy)"):
		return "healthy"
	case strings.Contains(status, "(health: starting)"), strings.Contains(status, "(starting)"):
		return "starting"
	}
	return "none"
}

// healthClass colors a health tag: healthy green, unhealthy red, else grey.
func healthClass(h string) string {
	switch h {
	case "healthy":
		return "ok"
	case "unhealthy":
		return "bad"
	}
	return ""
}

// upStatus is the runtime's status text without its health suffix, e.g.
// "Up 4 hours" or "Exited (0) 40 hours ago".
func upStatus(status string) string {
	for _, suffix := range []string{"(healthy)", "(unhealthy)", "(health: starting)", "(starting)"} {
		if i := strings.LastIndex(status, suffix); i >= 0 {
			return strings.TrimSpace(status[:i] + status[i+len(suffix):])
		}
	}
	return status
}
