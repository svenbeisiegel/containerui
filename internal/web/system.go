package web

import (
	"net/http"
	goruntime "runtime"

	"github.com/svenbeisiegel/containerui"
	"github.com/svenbeisiegel/containerui/internal/hostinfo"
)

// ---- System section ----
//
// The System section has four tabs, shown in the app bar: Info (/system),
// System (/system/usage, the live usage), Logs (/system/logs, the host
// errors of the journal and the system log) and Events (/system/events,
// the actions done through ContainerUI, activity.go). A tab with nothing
// to show is left out.

// pageTab is a tab of a section, shown in the app bar.
type pageTab struct {
	Href, Label string
	Current     bool
	Badge       int  // unread count shown after the label
	Running     bool // the dot of a running activity entry
}

// Tabs of the System section.
const (
	tabInfo   = "info"
	tabUsage  = "usage"
	tabLogs   = "logs"
	tabEvents = "events"
)

// hasSystemLogs reports whether the Logs tab exists: host errors are
// collected or the platform has a system log.
func (s *Server) hasSystemLogs() bool { return s.events != nil || s.hostlog != nil }

// systemPage is a page of the System section with its tabs.
func (s *Server) systemPage(r *http.Request, title, tab string, data any) page {
	p := s.newPage(r, title, "system", data)
	add := func(id, href, label string) *pageTab {
		p.Tabs = append(p.Tabs, pageTab{Href: href, Label: label, Current: id == tab})
		return &p.Tabs[len(p.Tabs)-1]
	}
	add(tabInfo, "/system", "Info")
	add(tabUsage, "/system/usage", "System")
	if s.hasSystemLogs() {
		add(tabLogs, "/system/logs", "Logs").Badge = p.EventsUnread
	}
	if p.HasActivity {
		add(tabEvents, "/system/events", "Events").Running = p.ActivityRunning
	}
	return p
}

// systemInfo is the Info tab: the host ContainerUI runs on and which
// ContainerUI this is.
type systemInfo struct {
	Version  string
	Platform string // GOOS/GOARCH of this build
	Host     hostinfo.Info
}

// systemLive is the System tab, which refreshes itself: usage numbers,
// disks and the busiest processes.
type systemLive struct {
	Host hostinfo.Info
	Sort string // "cpu" or "mem": the order of the process table
}

// Procs returns the process table in the chosen order.
func (v systemLive) Procs() []hostinfo.Process {
	if v.Sort == "mem" {
		return v.Host.TopMem
	}
	return v.Host.TopCPU
}

func (s *Server) systemLive(r *http.Request) systemLive {
	v := systemLive{Host: s.hostinfo(r.Context()), Sort: "cpu"}
	if r.URL.Query().Get("sort") == "mem" {
		v.Sort = "mem"
	}
	return v
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	d := systemInfo{
		Version:  s.version,
		Platform: goruntime.GOOS + "/" + goruntime.GOARCH,
		Host:     s.hostinfo(r.Context()),
	}
	s.render(w, "system", s.systemPage(r, "System", tabInfo, d))
}

// handleSystemUsage renders the System tab: usage, disks and processes.
func (s *Server) handleSystemUsage(w http.ResponseWriter, r *http.Request) {
	s.render(w, "system_usage", s.systemPage(r, "System usage", tabUsage, s.systemLive(r)))
}

// handleSystemPartial serves the self-refreshing part of the System tab.
func (s *Server) handleSystemPartial(w http.ResponseWriter, r *http.Request) {
	s.renderPartial(w, "system_live", s.systemLive(r))
}

// systemLogs is the Logs tab: the host errors (nil when none are
// collected) and the system log panel (nil when the platform has none).
type systemLogs struct {
	Events *eventsView
	Logs   *sysLogsView
}

// handleSystemLogs renders the Logs tab.
func (s *Server) handleSystemLogs(w http.ResponseWriter, r *http.Request) {
	if !s.hasSystemLogs() {
		http.NotFound(w, r)
		return
	}
	var d systemLogs
	if s.events != nil {
		f, n := eventsFilter(r)
		v := s.loadEvents(f, n)
		d.Events = &v
	}
	d.Logs = s.sysLogsPanel(r.Context())
	s.render(w, "system_logs", s.systemPage(r, "System logs", tabLogs, d))
}

// handleLicenses serves the third-party notices, the licenses of the
// open-source components in this binary, as plain text.
func (s *Server) handleLicenses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(containerui.Notices))
}
