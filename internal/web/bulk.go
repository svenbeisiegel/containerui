package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/svenbeisiegel/containerui/internal/compose"
	"github.com/svenbeisiegel/containerui/internal/runtime"
)

// Bulk actions: the list pages' tables have a checkbox per row; the
// buttons in the page head act on every selected row at once. A selected
// row the action does not fit (start on a running container, delete on a
// built-in network) is skipped without a word. One activity records the
// rows that were acted on; nothing applicable records nothing. Compose
// actions start one job per project, as the row menus do.

// bulkValues returns the posted values of the field, trimmed, without
// empty ones and duplicates, in the order sent.
func bulkValues(r *http.Request, field string) []string {
	_ = r.ParseForm()
	var out []string
	for _, v := range r.PostForm[field] {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// bulkItem is one selected row the action applies to.
type bulkItem struct {
	Key   string // what the runtime call gets (ID, ref, name)
	Label string // how the activity names it
	Force bool
}

// runBulk acts on items one after the other and records the outcome as
// one activity of kind: "<verb> <label>" for a single item, "<verb> <n>
// <noun>" for more. It returns false (and records nothing) when items is
// empty. done is the past tense of the verb ("stopped").
func (s *Server) runBulk(w http.ResponseWriter, r *http.Request, kind, verb, done, noun string, items []bulkItem,
	do func(ctx context.Context, it bulkItem) error) (msg, errMsg string, act *activity, ok bool) {
	if len(items) == 0 {
		return "", "", nil, false
	}
	target := verb + " " + items[0].Label
	if len(items) > 1 {
		target = fmt.Sprintf("%s %d %s", verb, len(items), noun)
	}
	act = s.beginActivity(r, kind, target)
	user := sessionFrom(r).Username
	var okNames, failed []string
	for _, it := range items {
		if err := do(r.Context(), it); err != nil {
			s.log.Warn("bulk action failed", "kind", kind, "action", verb, "target", it.Key, "user", user, "error", err)
			failed = append(failed, fmt.Sprintf("%s: %s", it.Label, userError(err)))
			act.progress(fmt.Sprintf("%s: failed: %s", it.Label, userError(err)))
			continue
		}
		s.log.Info("bulk action", "kind", kind, "action", verb, "target", it.Key, "user", user)
		okNames = append(okNames, it.Label)
		act.progress(it.Label + ": " + done)
	}
	if len(failed) > 0 {
		errMsg = fmt.Sprintf("Could not %s %s.", verb, strings.Join(failed, "; "))
		if len(okNames) > 0 {
			errMsg += fmt.Sprintf(" %s: %s.", upperFirst(done), strings.Join(okNames, ", "))
		}
		return "", errMsg, act, true
	}
	if len(okNames) == 1 {
		return fmt.Sprintf("%s %s %s.", upperFirst(singular(noun)), okNames[0], done), "", act, true
	}
	return fmt.Sprintf("%s %d %s: %s.", upperFirst(done), len(okNames), noun, strings.Join(okNames, ", ")), "", act, true
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func singular(noun string) string { return strings.TrimSuffix(noun, "s") }

// finishBulk ends the activity (if any) and answers with the list's
// table, or a redirect to the list for clients without htmx.
func (s *Server) finishBulk(w http.ResponseWriter, r *http.Request, act *activity, msg, errMsg, list string, table func()) {
	redirecting := !isHTMX(r)
	if act != nil {
		act.finish(w, r, msg, errMsg, nil, redirecting)
	}
	if redirecting {
		redirect(w, r, list)
		return
	}
	table()
}

// ---- containers ----

func (s *Server) handleBulkContainers(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	switch action {
	case "start", "stop":
	case "restart":
		if !s.caps().Restart {
			http.NotFound(w, r)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	ids := bulkValues(r, "id")
	cs, err := s.rt.ListContainers(r.Context(), runtime.ListContainersOpts{All: true})
	var items []bulkItem
	if err == nil {
		for _, c := range cs {
			if !slices.Contains(ids, c.ID) {
				continue
			}
			if running := c.State.IsRunning(); running == (action == "start") {
				continue // start a running one, stop or restart a stopped one
			}
			items = append(items, bulkItem{Key: c.ID, Label: c.Name})
		}
	}
	done := map[string]string{"start": "started", "stop": "stopped", "restart": "restarted"}[action]
	msg, errMsg, act, _ := s.runBulk(w, r, containerJobKind, action, done, "containers", items,
		func(ctx context.Context, it bulkItem) error {
			switch action {
			case "start":
				return s.rt.StartContainer(ctx, it.Key)
			case "stop":
				return s.rt.StopContainer(ctx, it.Key, nil)
			default:
				return s.rt.RestartContainer(ctx, it.Key, nil)
			}
		})
	s.finishBulk(w, r, act, msg, errMsg, "/containers", func() {
		s.renderPartial(w, "containers_table", s.loadContainers(r))
	})
}

// ---- compose ----

// composeBulkApplies tells whether a compose action fits the project:
// start one that is deployed and not fully running, stop or restart one
// with running containers.
func composeBulkApplies(p compose.Project, action string) bool {
	if action == "start" {
		return p.Deployed() && p.Running < p.Total
	}
	return p.Running > 0
}

func (s *Server) handleBulkCompose(w http.ResponseWriter, r *http.Request) {
	c, ok := s.requireCompose(w, r)
	if !ok {
		return
	}
	action := r.PathValue("action")
	if !slices.Contains([]string{"start", "stop", "restart"}, action) {
		http.NotFound(w, r)
		return
	}
	names := bulkValues(r, "project")
	ps, err := s.loadProjects(r.Context())
	started := false
	if err == nil {
		for _, p := range ps {
			if !slices.Contains(names, p.Name) || !composeBulkApplies(p, action) || s.composeBusy(p.Name) {
				continue
			}
			t := s.target(p)
			if err := s.startComposeJob(r, p.Name, action, func(ctx context.Context, progress func(string)) error {
				return c.ComposeAction(ctx, t, action, progress)
			}); err == nil {
				started = true
			}
		}
	}
	if !isHTMX(r) {
		redirect(w, r, "/compose")
		return
	}
	if started {
		activityChanged(w, r) // the jobs run: their toasts show them
	}
	s.renderPartial(w, "compose_table", s.loadComposeList(r))
}

// ---- images ----

func (s *Server) handleBulkImageDelete(w http.ResponseWriter, r *http.Request) {
	refs := bulkValues(r, "ref")
	imgs, err := s.rt.ListImages(r.Context())
	var items []bulkItem
	if err == nil {
		cs, _ := s.rt.ListContainers(r.Context(), runtime.ListContainersOpts{All: true})
		for _, img := range imgs {
			ref := img.Ref()
			if !slices.Contains(refs, ref) {
				continue
			}
			if slices.ContainsFunc(cs, func(c runtime.Container) bool { return c.State.IsRunning() && containerUsesImage(c, img) }) {
				continue // a running container uses it
			}
			// Like the row's Delete: an image stopped containers were
			// created from is removed anyway.
			items = append(items, bulkItem{Key: ref, Label: ref, Force: img.Containers > 0})
		}
	}
	msg, errMsg, act, _ := s.runBulk(w, r, imageJobKind, "delete", "deleted", "images", items,
		func(ctx context.Context, it bulkItem) error {
			if err := s.rt.RemoveImage(ctx, it.Key, it.Force); err != nil {
				return err
			}
			if s.updates != nil {
				s.updates.Refresh(ctx, it.Key)
			}
			return nil
		})
	s.finishBulk(w, r, act, msg, errMsg, "/images", func() { s.renderImagesTable(w, r) })
}

// ---- volumes ----

func (s *Server) handleBulkVolumeDelete(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	names := bulkValues(r, "volume")
	vols, err := s.rt.ListVolumes(r.Context())
	var items []bulkItem
	if err == nil {
		users, _ := s.volumeUsage(r.Context())
		for _, v := range vols {
			if slices.Contains(names, v.Name) && len(users[v.Name]) == 0 {
				items = append(items, bulkItem{Key: v.Name, Label: v.Name})
			}
		}
	}
	msg, errMsg, act, _ := s.runBulk(w, r, volumeJobKind, "delete", "deleted", "volumes", items,
		func(ctx context.Context, it bulkItem) error { return s.rt.RemoveVolume(ctx, it.Key, false) })
	s.finishBulk(w, r, act, msg, errMsg, "/volumes", func() {
		s.renderPartial(w, "volumes_table", s.loadVolumes(r))
	})
}

// ---- networks ----

func (s *Server) handleBulkNetworkDelete(w http.ResponseWriter, r *http.Request) {
	if !s.networksSupported(w, r) {
		return
	}
	names := bulkValues(r, "network")
	nets, err := s.rt.ListNetworks(r.Context())
	var items []bulkItem
	if err == nil {
		_, users := s.networkUsers(r.Context())
		for _, n := range nets {
			if slices.Contains(names, n.Name) && !runtime.IsPredefinedNetwork(n.Name) && len(users[n.Name]) == 0 {
				items = append(items, bulkItem{Key: n.Name, Label: n.Name})
			}
		}
	}
	msg, errMsg, act, _ := s.runBulk(w, r, networkJobKind, "delete", "deleted", "networks", items,
		func(ctx context.Context, it bulkItem) error {
			err := s.rt.RemoveNetwork(ctx, it.Key)
			if errors.Is(err, runtime.ErrNotFound) {
				return nil // gone already
			}
			return err
		})
	s.finishBulk(w, r, act, msg, errMsg, "/networks", func() {
		s.renderPartial(w, "networks_table", s.loadNetworks(r))
	})
}
