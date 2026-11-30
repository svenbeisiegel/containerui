package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/svenbeisiegel/containerui/internal/jobs"
)

// ---- activity ----
//
// The Activity tab of the Events section (/events/activity) lists what
// was done through ContainerUI recently, by any user: image pulls,
// compose actions, container recreates and volume restores run as
// background jobs, the other actions finish within the request and are
// recorded as finished jobs. The jobs manager keeps the newest
// jobs.MaxHistory of them, also across restarts. When an entry finishes,
// the user who started it gets a toast on whatever page they are on.

// Job kinds of the recorded actions.
const (
	pullJobKind      = "pull"
	imageJobKind     = "image"
	volumeJobKind    = "volume"
	networkJobKind   = "network"
	containerJobKind = "container"
	// composeJobKind (compose.go) and jobRecreate (recreate.go) are jobs too.
)

// activityKinds are the job kinds the Activity tab lists, with their labels.
var activityKinds = []struct{ Kind, Label string }{
	{pullJobKind, "Image pull"},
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

// activityEntry is a job shown in the Activity tab or as a toast.
type activityEntry struct {
	jobs.Job
	Label string // what kind of action it is
}

// Summary is the line a toast shows: the error, the message of an action
// recorded when it finished, or the last output line of a background job.
func (e activityEntry) Summary() string {
	switch {
	case e.Error != "":
		return e.Error
	case len(e.Lines) == 0:
		return ""
	case e.Started.Equal(e.Finished):
		return e.Lines[0]
	default:
		return e.Lines[len(e.Lines)-1]
	}
}

// activityView is the list of the Activity tab.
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
	// sessToastSeen (uint64) holds the DoneSeq of the last finished job
	// this session got a toast for, or that had finished when it began.
	sessToastSeen = "toast-seen"
)

// maxToasts is how many toasts one poll shows at most, the newest.
const maxToasts = 5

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

// hasActivity reports whether the Activity tab exists: not in Kubernetes
// mode, which records no actions.
func (s *Server) hasActivity() bool { return s.kube == nil }

// activityRunning reports whether an activity job runs, for the dot in
// the navigation.
func (s *Server) activityRunning() bool {
	return s.hasActivity() && s.jobs.AnyRunning(allActivityKinds()...)
}

// startToasts makes a new session's toasts start with the jobs that
// finish from now on.
func (s *Server) startToasts(r *http.Request) {
	if sess := sessionFrom(r); sess != nil && sess.Get(sessToastSeen) == nil {
		sess.Set(sessToastSeen, s.jobs.LastDone())
	}
}

// recordActivity adds a finished action to the Activity tab. msg is shown
// on success, errMsg (already user-facing) marks it failed; out holds
// output lines. An htmx response that is not a redirect makes the page
// poll for its toast right away (redirecting: the next page polls on load).
func (s *Server) recordActivity(w http.ResponseWriter, r *http.Request, kind, target, msg, errMsg string, out []string, redirecting bool) {
	var err error
	lines := out
	if errMsg != "" {
		err = errors.New(errMsg)
	} else if msg != "" {
		lines = append([]string{msg}, out...)
	}
	s.jobs.Record(kind, target, sessionFrom(r).Username, lines, err)
	if !redirecting {
		activityChanged(w, r)
	}
}

// activityChanged tells an htmx page that an action was recorded or a job
// started: it polls the toasts (and the running dot) and refreshes the
// Activity list.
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

// activityPage is the data of the Activity tab.
type activityPage struct {
	List activityView
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	if !s.hasActivity() {
		http.NotFound(w, r)
		return
	}
	s.render(w, "activity", s.newPage(r, "Activity", "activity", activityPage{List: s.loadActivity(r)}))
}

// handleActivityPartial renders the list of the Activity tab, which polls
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
		redirect(w, r, localReturn(r.PostFormValue("return"), "/events/activity"))
		return
	}
	s.renderPartial(w, "activity_list", s.loadActivity(r))
}

// toastsView is what a toast poll renders.
type toastsView struct {
	Toasts  []activityEntry // in the order they finished
	Running bool            // an activity job runs: the dot in the navigation
}

// refreshKinds are the job kinds whose end changes the images and compose
// views, which reload when a toast for one is shown.
var refreshKinds = []string{pullJobKind, composeJobKind, jobRecreate}

// handleToasts renders a toast for each of the user's activity entries
// that finished since the last poll of this session. The page appends
// them to its toast stack; app.js dismisses them.
func (s *Server) handleToasts(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	v := toastsView{Running: s.activityRunning()}
	seen, ok := sess.Get(sessToastSeen).(uint64)
	if !ok || !s.hasActivity() {
		sess.Set(sessToastSeen, s.jobs.LastDone())
		s.renderPartial(w, "toasts", v)
		return
	}
	done := s.jobs.FinishedSince(seen, sess.Username, allActivityKinds()...)
	if n := len(done); n > 0 {
		sess.Set(sessToastSeen, done[n-1].DoneSeq())
	}
	if len(done) > maxToasts {
		done = done[len(done)-maxToasts:]
	}
	refresh := false
	for _, j := range done {
		v.Toasts = append(v.Toasts, activityEntry{Job: j, Label: activityLabel(j.Kind)})
		refresh = refresh || slices.Contains(refreshKinds, j.Kind)
	}
	if refresh {
		addTrigger(w, "images-changed, compose-changed")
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
