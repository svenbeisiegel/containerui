package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/svenbeisiegel/containerui/internal/jobs"
)

// ---- activity ----
//
// The Events tab of the System section (/system/events) lists what
// was done through ContainerUI recently, by any user: image pulls and imports,
// compose actions, container recreates and volume restores run as
// background jobs, the other actions run within the request (as a job
// from beginActivity to finish). The jobs manager keeps the newest
// jobs.MaxHistory of them, also across restarts. The user who started an
// entry gets one toast for it on whatever page they are on: it shows the
// entry running and is updated when it ends (handleToasts).

// Job kinds of the recorded actions.
const (
	pullJobKind      = "pull"
	importJobKind    = "import"
	imageJobKind     = "image"
	volumeJobKind    = "volume"
	networkJobKind   = "network"
	containerJobKind = "container"
	// composeJobKind (compose.go) and jobRecreate (recreate.go) are jobs too.
)

// activityKinds are the job kinds the Events tab lists, with their labels.
var activityKinds = []struct{ Kind, Label string }{
	{pullJobKind, "Image pull"},
	{importJobKind, "Image import"},
	{imageJobKind, "Image"},
	{volumeJobKind, "Volume"},
	{networkJobKind, "Network"},
	{containerJobKind, "Container"},
	{jobRecreate, "Recreate"},
	{composeJobKind, "Compose"},
}

func allActivityKinds() []string {
	out := make([]string, len(activityKinds))
	for i, k := range activityKinds {
		out[i] = k.Kind
	}
	return out
}

// activityEntry is a job shown in the Events tab or as a toast.
type activityEntry struct {
	jobs.Job
	Label string // what kind of action it is
}

// Summary is the line a toast shows: the error, the result message, or
// the last output line (of a running job: "Running…" until it has one).
// Entries saved before jobs had a message were recorded when they
// finished with their message as the first line.
func (e activityEntry) Summary() string {
	switch {
	case e.Error != "":
		return e.Error
	case e.Msg != "":
		return e.Msg
	case len(e.Lines) == 0:
		if !e.Done() {
			return "Running…"
		}
		return ""
	case e.Done() && e.Started.Equal(e.Finished):
		return e.Lines[0]
	default:
		return e.Lines[len(e.Lines)-1]
	}
}

// activityView is the list of the Events tab.
type activityView struct {
	Entries    []activityEntry // newest first
	AnyRunning bool            // an entry runs (keeps the list polling)
	CSRF       string
}

// Session keys of the activity.
const (
	// sessActivityCleared (uint64) holds the Seq of the newest entry when
	// the user cleared the list; older entries are not shown to them. A
	// sequence rather than a time, since the clock can give an action
	// recorded right after the clear the same time (Windows).
	sessActivityCleared = "activity-cleared"
	// sessToastFrom (uint64) holds the Seq of the newest job when the
	// session began: only later jobs get a toast.
	sessToastFrom = "toast-from"
	// sessToastSeen (uint64) holds the DoneSeq of the last finished job
	// a toast poll of this session saw, or that had finished when it
	// began; a newly finished pull, compose or recreate job refreshes the
	// images and compose views.
	sessToastSeen = "toast-seen"
)

const (
	// maxToasts is how many toasts the stack shows at most, the newest.
	maxToasts = 3
	// toastLife is how long the toast of a finished activity stays.
	toastLife = 15 * time.Second
)

// toastClock tells the toast poll the time; tests move it on.
var toastClock = time.Now

func (s *Server) loadActivity(r *http.Request) activityView {
	sess := sessionFrom(r)
	v := activityView{CSRF: sess.CSRF}
	cleared, _ := sess.Get(sessActivityCleared).(uint64)
	for _, j := range s.jobs.List(allActivityKinds()...) { // newest first
		if !j.Done() {
			v.AnyRunning = true
		}
		if j.Seq() > cleared {
			v.Entries = append(v.Entries, activityEntry{Job: j, Label: activityLabel(j.Kind)})
		}
	}
	return v
}

func activityLabel(kind string) string {
	for _, k := range activityKinds {
		if k.Kind == kind {
			return k.Label
		}
	}
	return kind
}

// hasActivity reports whether the Events tab exists: not in Kubernetes
// mode, which records no actions.
func (s *Server) hasActivity() bool { return s.kube == nil }

// activityRunning reports whether an activity job runs, for the dot in
// the navigation.
func (s *Server) activityRunning() bool {
	return s.hasActivity() && s.jobs.AnyRunning(allActivityKinds()...)
}

// startToasts makes a new session's toasts start with the jobs that
// begin from now on.
func (s *Server) startToasts(r *http.Request) {
	sess := sessionFrom(r)
	if sess == nil {
		return
	}
	if sess.Get(sessToastFrom) == nil {
		sess.Set(sessToastFrom, s.jobs.LastSeq())
	}
	if sess.Get(sessToastSeen) == nil {
		sess.Set(sessToastSeen, s.jobs.LastDone())
	}
}

// activity is an action performed within the request, shown under System
// → Events and as a toast as running from beginActivity until finish.
type activity struct{ run *jobs.Run }

// beginActivity adds a running action of the session's user to the
// Events tab; the handler performs it and then calls finish.
func (s *Server) beginActivity(r *http.Request, kind, target string) *activity {
	return &activity{run: s.jobs.Begin(kind, target, sessionFrom(r).Username)}
}

// retarget changes what the running action acts on.
func (a *activity) retarget(target string) { a.run.SetTarget(target) }

// progress adds an output line to the running action.
func (a *activity) progress(line string) { a.run.Progress(line) }

// finish ends the action. msg is shown on success, errMsg (already
// user-facing) marks it failed; out holds output lines. An htmx response
// that is not a redirect makes the page poll for its toast right away
// (redirecting: the next page polls on load); a failure also triggers
// activity-failed, which keeps a header menu's form as it was.
func (a *activity) finish(w http.ResponseWriter, r *http.Request, msg, errMsg string, out []string, redirecting bool) {
	var err error
	lines := out
	if errMsg != "" {
		err = errors.New(errMsg)
	} else if msg != "" {
		lines = append([]string{msg}, out...)
	}
	a.run.Finish(msg, lines, err)
	if err != nil && isHTMX(r) {
		addTrigger(w, "activity-failed")
	}
	if !redirecting {
		activityChanged(w, r)
	}
}

// recordActivity adds an action that already ended to the Events tab,
// such as one refused before it reached the runtime; see finish.
func (s *Server) recordActivity(w http.ResponseWriter, r *http.Request, kind, target, msg, errMsg string, out []string, redirecting bool) {
	s.beginActivity(r, kind, target).finish(w, r, msg, errMsg, out, redirecting)
}

// activityChanged tells an htmx page that an action was recorded or a job
// started: it polls the toasts (and the running dot) and refreshes the
// Events list.
func activityChanged(w http.ResponseWriter, r *http.Request) {
	if isHTMX(r) {
		addTrigger(w, "activity-recorded")
	}
}

// addTrigger adds an htmx event to the response's HX-Trigger header.
func addTrigger(w http.ResponseWriter, event string) {
	if t := w.Header().Get("HX-Trigger"); t != "" {
		event = t + ", " + event
	}
	w.Header().Set("HX-Trigger", event)
}

// activityPage is the data of the Events tab.
type activityPage struct {
	List activityView
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	if !s.hasActivity() {
		http.NotFound(w, r)
		return
	}
	s.render(w, "system_events", s.systemPage(r, "System events", tabEvents, activityPage{List: s.loadActivity(r)}))
}

// handleActivityPartial renders the list of the Events tab, which polls
// every second while an entry runs.
func (s *Server) handleActivityPartial(w http.ResponseWriter, r *http.Request) {
	s.renderPartial(w, "activity_list", s.loadActivity(r))
}

// handleActivityClear hides the shown entries for this user until newer
// actions happen.
func (s *Server) handleActivityClear(w http.ResponseWriter, r *http.Request) {
	var newest uint64
	if l := s.jobs.List(allActivityKinds()...); len(l) > 0 {
		newest = l[0].Seq()
	}
	sessionFrom(r).Set(sessActivityCleared, newest)
	if !isHTMX(r) {
		redirect(w, r, localReturn(r.PostFormValue("return"), "/system/events"))
		return
	}
	s.renderPartial(w, "activity_list", s.loadActivity(r))
}

// toastsView is what a toast poll renders.
type toastsView struct {
	Toasts  []toastEntry // oldest first
	Running bool         // an activity job runs: the dot in the navigation
}

// toastEntry is the toast of an activity entry.
type toastEntry struct {
	activityEntry
	// Left is how many milliseconds the toast of a finished entry stays.
	Left int64
}

// refreshKinds are the job kinds whose end changes the containers, images
// and compose views, which reload when a poll sees one finish.
var refreshKinds = []string{pullJobKind, importJobKind, composeJobKind, jobRecreate}

// handleToasts renders the toasts of the user's activity entries that
// began in this session and run, or finished less than toastLife ago:
// the newest maxToasts of them, each with its job's ID, so the page
// (app.js) updates a toast in place when its entry finishes, and keeps
// toasts the user closed away.
func (s *Server) handleToasts(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	v := toastsView{Running: s.activityRunning()}
	from, ok := sess.Get(sessToastFrom).(uint64)
	if !ok || !s.hasActivity() {
		s.startToasts(r)
		s.renderPartial(w, "toasts", v)
		return
	}
	now := toastClock()
	for _, j := range s.jobs.List(allActivityKinds()...) { // newest first
		if len(v.Toasts) == maxToasts || j.Seq() <= from {
			break
		}
		if j.Owner != sess.Username {
			continue
		}
		t := toastEntry{activityEntry: activityEntry{Job: j, Label: activityLabel(j.Kind)}}
		if j.Done() {
			if t.Left = (toastLife - now.Sub(j.Finished)).Milliseconds(); t.Left <= 0 {
				continue
			}
		}
		v.Toasts = append(v.Toasts, t)
	}
	slices.Reverse(v.Toasts)

	// LastDone first: a job that finishes in between refreshes twice
	// rather than never.
	seen, _ := sess.Get(sessToastSeen).(uint64)
	last := s.jobs.LastDone()
	done := s.jobs.FinishedSince(seen, sess.Username, refreshKinds...)
	if last > seen {
		sess.Set(sessToastSeen, last)
	}
	if len(done) > 0 {
		// After the settle: a list that the action's own response replaced
		// just now listens only once htmx settled it, and a fast job can be
		// done by then. Nothing else reloads the list when the auto-refresh
		// is off.
		w.Header().Set("HX-Trigger-After-Settle", "containers-changed, images-changed, compose-changed")
	}
	s.renderPartial(w, "toasts", v)
}

// localReturn is to if it is a path of this site, else def.
func localReturn(to, def string) string {
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.ContainsAny(to, "\\\r\n") {
		return def
	}
	return to
}
