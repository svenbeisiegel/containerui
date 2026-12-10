package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/svenbeisiegel/containerui/internal/runtime"
	"github.com/svenbeisiegel/containerui/internal/updates"
)

// ---- dashboard ----

type dashboardView struct {
	Info       runtime.Info
	InfoErr    string
	Containers []runtime.Container // all containers
	Running    []runtime.Container
	ContErr    string
	Images     int // counts for the cards
	Volumes    int
	Networks   int
	Projects   int // compose projects, if supported
	Caps       runtime.Capabilities
	Updated    time.Time
	Metrics    *metricsView            // nil: the runtime reports no resource usage
	Current    map[string]currentStats // latest values by container ID
}

// loadDashboard queries everything concurrently; a failing section only
// shows its own error. Showing the dashboard makes the metrics sampler
// sample at its dashboard interval (see metricsSampler).
func (s *Server) loadDashboard(ctx context.Context) dashboardView {
	v := dashboardView{Caps: s.caps(), Updated: time.Now()}
	if s.metrics != nil && v.Caps.Stats {
		s.metrics.touch()
	}
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	run(func() {
		var err error
		if v.Info, err = s.rt.Info(ctx); err != nil {
			v.InfoErr = userError(err)
		}
	})
	run(func() {
		cs, err := s.rt.ListContainers(ctx, runtime.ListContainersOpts{All: true})
		if err != nil {
			v.ContErr = userError(err)
			return
		}
		v.Containers = cs
		for _, c := range cs {
			if c.State.IsRunning() {
				v.Running = append(v.Running, c)
			}
		}
	})
	run(func() {
		if images, err := s.rt.ListImages(ctx); err == nil {
			v.Images = len(images)
		}
	})
	if v.Caps.Volumes {
		run(func() {
			if vols, err := s.rt.ListVolumes(ctx); err == nil {
				v.Volumes = len(vols)
			}
		})
	}
	if v.Caps.Networks {
		run(func() {
			if nets, err := s.rt.ListNetworks(ctx); err == nil {
				v.Networks = len(nets)
			}
		})
	}
	if _, ok := s.composer(); ok {
		run(func() {
			if ps, err := s.loadProjects(ctx); err == nil {
				v.Projects = len(ps)
			}
		})
	}
	wg.Wait()
	if s.metrics != nil && v.Caps.Stats {
		snap := s.metrics.snapshot()
		now := time.Now()
		v.Metrics = s.metrics.buildMetricsView(snap, now)
		v.Current = currentFor(v.Running, snap, now, 3*s.metrics.interval)
	}
	return v
}

// handleDashboard shows the dashboard with the history and disk usage
// collected in the background, and measures the disk usage once more; the
// partial the page polls shows the result when it is done.
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if s.metrics != nil && s.caps().Stats {
		s.metrics.refreshDisk()
	}
	s.render(w, "dashboard", s.newPage(r, "Dashboard", "dashboard", s.loadDashboard(r.Context())))
}

func (s *Server) handleDashboardPartial(w http.ResponseWriter, r *http.Request) {
	s.renderPartial(w, "dashboard_body", s.loadDashboard(r.Context()))
}

// ---- containers ----

type containersView struct {
	Containers []runtime.Container
	// Updates lists the newer images a container can be updated to, by ID.
	Updates map[string][]updates.Candidate
	// ImageRefs: the repo@digest of the superseded image a container
	// runs, by ID, for those the runtime lists by image ID.
	ImageRefs map[string]string
	Err       string
	Caps      runtime.Capabilities
	CSRF      string
}

func (s *Server) loadContainers(r *http.Request) containersView {
	v := containersView{Caps: s.caps(), CSRF: sessionFrom(r).CSRF}
	cs, err := s.rt.ListContainers(r.Context(), runtime.ListContainersOpts{All: true})
	if err != nil {
		v.Err = userError(err)
	}
	v.Containers = cs
	v.ImageRefs = s.supersededRefs(r.Context(), cs)
	if s.updates != nil {
		v.Updates = map[string][]updates.Candidate{}
		for _, c := range cs {
			if cands := s.updates.ForContainer(c); len(cands) > 0 {
				v.Updates[c.ID] = cands
			}
		}
	}
	return v
}

func (s *Server) handleContainers(w http.ResponseWriter, r *http.Request) {
	s.render(w, "containers", s.newPage(r, "Containers", "containers", s.loadContainers(r)))
}

func (s *Server) handleContainersPartial(w http.ResponseWriter, r *http.Request) {
	s.renderPartial(w, "containers_table", s.loadContainers(r))
}

type containerDetailView struct {
	ID        string
	CSRF      string
	Container *runtime.Container
	Inspect   string
	// Info is read from the inspect document (HasInfo: it could be).
	Info    containerInfo
	HasInfo bool
	Err     string
	Caps    runtime.Capabilities
	// Project is the compose project managing the container ("" if none).
	Project string
	// Updates lists the newer images the update check found; the
	// container list's menu offers to update to them.
	Updates []updates.Candidate
	// Job is the running or recent recreate job of the container.
	Job *recreateJobView
	// ImageRef: the repo@digest of the superseded image the container
	// runs, when the runtime lists it by image ID.
	ImageRef string
}

func (s *Server) handleContainerDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v := containerDetailView{ID: id, Caps: s.caps(), CSRF: sessionFrom(r).CSRF}
	if cs, err := s.rt.ListContainers(r.Context(), runtime.ListContainersOpts{All: true}); err == nil {
		for i := range cs {
			if cs[i].ID == id || cs[i].Name == id {
				v.Container = &cs[i]
			}
		}
		if v.Container != nil {
			v.ImageRef = s.supersededRefs(r.Context(), []runtime.Container{*v.Container})[v.Container.ID]
		}
	}
	var inspectErr error
	if v.Caps.Inspect {
		raw, err := s.rt.InspectContainer(r.Context(), id)
		if err != nil {
			inspectErr = err
			v.Err = userError(err)
		} else {
			v.Inspect = prettyJSON(raw)
			v.Info, v.HasInfo = parseContainerInfo(raw)
		}
	}
	name := id
	if v.Container != nil {
		name = v.Container.Name
	}
	if j := s.recreateJob(name); j != nil {
		v.Job = &recreateJobView{Name: name, Job: j}
	}
	if v.Job != nil && !v.Job.Job.Done() && errors.Is(inspectErr, runtime.ErrNotFound) {
		// A running recreate renamed the old container away after it was
		// listed; the job panel reloads the page once it is done.
		v.Err = ""
	}
	if v.Container == nil && v.Inspect == "" {
		if v.Job != nil {
			// Between removing the old and creating the new container.
			v.Err = ""
		} else {
			w.WriteHeader(http.StatusNotFound)
			if v.Err == "" {
				v.Err = "Container " + id + " not found."
			}
		}
	}
	title := id
	if v.Container != nil {
		title = v.Container.Name
		v.Project = v.Container.Labels[runtime.LabelProject]
		if s.updates != nil {
			v.Updates = s.updates.ForContainer(*v.Container)
		}
	}
	s.render(w, "container_detail", s.newPage(r, "Container "+title, "containers", v))
}

// prettyJSON indents inspect output; invalid JSON is returned as is.
func prettyJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Indent(&buf, raw, "", "  ") != nil {
		return string(raw)
	}
	return buf.String()
}

func (s *Server) handleContainerAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	name := r.PostFormValue("name")
	if name == "" {
		name = shortID(id)
	}
	switch action {
	case "start", "stop", "restart", "delete":
	default:
		http.NotFound(w, r)
		return
	}
	// Recorded under Events → Activity; a toast shows it running and then
	// how it ended.
	act := s.beginActivity(r, containerJobKind, action+" "+name)
	ctx := r.Context()
	var err error
	var done string
	switch action {
	case "start":
		err, done = s.rt.StartContainer(ctx, id), "started"
	case "stop":
		err, done = s.rt.StopContainer(ctx, id, nil), "stopped"
	case "restart":
		if !s.caps().Restart {
			err = runtime.ErrUnsupported
		} else {
			err, done = s.rt.RestartContainer(ctx, id, nil), "restarted"
		}
	case "delete":
		err, done = s.rt.RemoveContainer(ctx, id, r.PostFormValue("force") == "true"), "deleted"
	}
	redirecting := !isHTMX(r) || r.PostFormValue("view") == "detail"
	if err != nil {
		s.log.Warn("container action failed", "action", action, "id", id, "user", sessionFrom(r).Username, "error", err)
		act.finish(w, r, "", userError(err), nil, redirecting)
	} else {
		s.log.Info("container action", "action", action, "id", id, "user", sessionFrom(r).Username)
		act.finish(w, r, fmt.Sprintf("Container %s %s.", name, done), "", nil, redirecting)
	}

	// Detail page and non-JS clients get a redirect; the list gets a fresh table.
	if redirecting {
		to := "/containers"
		if r.PostFormValue("view") == "detail" && (action != "delete" || err != nil) {
			to = "/containers/" + id
		}
		// A compose project page lists its containers with these actions.
		if ret := r.PostFormValue("return"); composeReturnRe.MatchString(ret) {
			to = ret
		}
		redirect(w, r, to)
		return
	}
	s.renderPartial(w, "containers_table", s.loadContainers(r))
}

type containerForm struct {
	Image, Name, Cmd, Env, Ports, Volumes, Network, Pull string
	Start                                                bool
	// Aliases and IP of the first network; more networks, one per line:
	// "name [alias=a,b] [ip=x.x.x.x]".
	NetworkAliases, NetworkIP, ExtraNetworks string

	// Advanced options; the raw text is kept for re-rendering.
	TTY, Interactive, AutoRemove, NoHealthcheck, Privileged           bool
	CPUs, Memory, Hostname, User, DNS, DNSSearch, DNSOptions, Ulimits string
	Restart, Entrypoint, WorkDir, Labels, ExtraHosts, CapAdd, CapDrop string
}

// AdvancedChanged reports whether any advanced option differs from its
// default, in which case the collapsed section is rendered open.
func (f containerForm) AdvancedChanged() bool {
	return !f.TTY || !f.Interactive || f.AutoRemove || f.NoHealthcheck || f.Privileged ||
		f.CPUs != "" || f.Memory != "" || f.Hostname != "" || f.User != "" ||
		f.DNS != "" || f.DNSSearch != "" || f.DNSOptions != "" || f.Ulimits != "" ||
		f.Entrypoint != "" || f.WorkDir != "" || f.ExtraHosts != "" || f.CapAdd != "" || f.CapDrop != ""
}

// RestartPolicies are the choices of the restart policy select; a value
// such as on-failure:3 is added by the template.
var RestartPolicies = []string{"no", "always", "unless-stopped", "on-failure"}

func (f containerForm) RestartPolicies() []string {
	if f.Restart != "" && !slices.Contains(RestartPolicies, f.Restart) {
		return append(slices.Clone(RestartPolicies), f.Restart)
	}
	return RestartPolicies
}

// containerEdit describes the container an edit form recreates.
type containerEdit struct {
	ID, Name   string
	Running    bool
	AutoRemove bool
	Lost       []string // settings that cannot be carried over
}

type containerNewView struct {
	Form     containerForm
	Err      string
	Images   []runtime.Image
	Networks []runtime.Network
	Edit     *containerEdit // nil: create a new container

	// Import (create only): what the form was filled from.
	Import *containerImport
	// MissingNetwork is the form's network if it does not exist (yet),
	// e.g. one named in an imported compose file.
	MissingNetwork string
}

func (s *Server) newContainerView(ctx context.Context, f containerForm, err string) containerNewView {
	v := containerNewView{Form: f, Err: err}
	v.Images, _ = s.rt.ListImages(ctx)
	if s.caps().Networks {
		v.Networks, _ = s.rt.ListNetworks(ctx)
		if f.Network != "" && !slices.ContainsFunc(v.Networks, func(n runtime.Network) bool { return n.Name == f.Network }) {
			v.MissingNetwork = f.Network
		}
	}
	return v
}

// defaultContainerForm is the empty create form.
func defaultContainerForm() containerForm {
	return containerForm{Pull: string(runtime.PullMissing), Start: true, TTY: true, Interactive: true}
}

// parseContainerForm reads the create / edit form.
func parseContainerForm(r *http.Request) containerForm {
	v := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	on := func(name string) bool { return r.PostFormValue(name) == "on" }
	return containerForm{
		Image:          v("image"),
		Name:           v("name"),
		Cmd:            r.PostFormValue("cmd"),
		Env:            r.PostFormValue("env"),
		Ports:          r.PostFormValue("ports"),
		Volumes:        r.PostFormValue("volumes"),
		Network:        r.PostFormValue("network"),
		NetworkAliases: v("network_aliases"),
		NetworkIP:      v("network_ip"),
		ExtraNetworks:  r.PostFormValue("extra_networks"),
		Pull:           r.PostFormValue("pull"),
		Start:          on("start"),

		TTY:           on("tty"),
		Interactive:   on("interactive"),
		AutoRemove:    on("rm"),
		NoHealthcheck: on("no_healthcheck"),
		Privileged:    on("privileged"),
		CPUs:          v("cpus"),
		Memory:        v("memory"),
		Hostname:      v("hostname"),
		User:          v("user"),
		DNS:           v("dns"),
		DNSSearch:     v("dns_search"),
		DNSOptions:    v("dns_option"),
		Ulimits:       v("ulimit"),
		Restart:       v("restart"),
		Entrypoint:    r.PostFormValue("entrypoint"),
		WorkDir:       v("workdir"),
		Labels:        r.PostFormValue("labels"),
		ExtraHosts:    v("add_host"),
		CapAdd:        v("cap_add"),
		CapDrop:       v("cap_drop"),
	}
}

func (s *Server) handleContainerCreate(w http.ResponseWriter, r *http.Request) {
	f := parseContainerForm(r)
	opts, err := f.toOpts()
	// "Create and attach": create stopped; the attach page starts the
	// container attached so its first output is not missed.
	attach := r.PostFormValue("attach") == "1" && s.caps().Attach
	if attach {
		opts.Start = false
	}
	if err == nil {
		s.setPullLabel(&opts, opts.Pull)
		target := opts.Name
		if target == "" {
			target = opts.Image
		}
		act := s.beginActivity(r, containerJobKind, "create "+target)
		var id string
		id, err = s.rt.CreateContainer(r.Context(), opts)
		name := opts.Name
		if name == "" && id != "" {
			name = shortID(id)
			act.retarget("create " + name)
		}
		if err == nil {
			s.log.Info("container created", "id", id, "image", opts.Image, "user", sessionFrom(r).Username)
			msg := fmt.Sprintf("Container %s created.", name)
			if opts.Start {
				msg = fmt.Sprintf("Container %s created and started.", name)
			}
			act.finish(w, r, msg, "", nil, true)
			if attach {
				http.Redirect(w, r, "/containers/"+id+"/attach?start=1", http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, "/containers", http.StatusSeeOther)
			return
		}
		if id != "" {
			// Created, but starting failed.
			act.finish(w, r, "", "Created, but not started: "+userError(err), nil, true)
			http.Redirect(w, r, "/containers/"+id, http.StatusSeeOther)
			return
		}
		act.finish(w, r, "", userError(err), nil, true)
	}
	// A form that does not parse is answered on the form alone; one the
	// runtime refused is also an activity (above).
	s.log.Warn("container create failed", "image", f.Image, "user", sessionFrom(r).Username, "error", err)
	w.WriteHeader(http.StatusUnprocessableEntity)
	s.render(w, "container_new", s.newPage(r, "Create container", "containers", s.newContainerView(r.Context(), f, userError(err))))
}

func (f containerForm) toOpts() (runtime.CreateContainerOpts, error) {
	opts := runtime.CreateContainerOpts{
		Image: f.Image, Name: f.Name,
		Pull: runtime.PullPolicy(f.Pull), Start: f.Start,
		TTY: f.TTY, Interactive: f.Interactive, AutoRemove: f.AutoRemove, NoHealthcheck: f.NoHealthcheck,
		CPUs: f.CPUs, Memory: f.Memory, Hostname: f.Hostname, User: f.User,
		DNS: fields(f.DNS), DNSSearch: fields(f.DNSSearch), DNSOptions: fields(f.DNSOptions), Ulimits: fields(f.Ulimits),
		RestartPolicy: f.Restart, WorkDir: f.WorkDir, Labels: lines(f.Labels),
		ExtraHosts: fields(f.ExtraHosts), CapAdd: fields(f.CapAdd), CapDrop: fields(f.CapDrop), Privileged: f.Privileged,
	}
	if opts.RestartPolicy == "no" {
		opts.RestartPolicy = ""
	}
	var errs []error
	cmd, err := splitArgs(f.Cmd)
	if err != nil {
		errs = append(errs, err)
	}
	opts.Cmd = cmd
	if strings.TrimSpace(f.Entrypoint) != "" {
		if opts.Entrypoint, err = splitArgs(f.Entrypoint); err != nil {
			errs = append(errs, err)
		}
	}
	if f.Network != "" {
		opts.Networks = []runtime.NetworkAttachment{{Name: f.Network, Aliases: fields(f.NetworkAliases), IP: f.NetworkIP}}
	} else if f.NetworkAliases != "" || f.NetworkIP != "" {
		errs = append(errs, fmt.Errorf("%w: network aliases and IP address need a network other than the default", runtime.ErrInvalid))
	}
	for _, l := range lines(f.ExtraNetworks) {
		n, err := parseNetworkLine(l)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(opts.Networks) == 0 {
			errs = append(errs, fmt.Errorf("%w: choose the first network before adding more networks", runtime.ErrInvalid))
			break
		}
		opts.Networks = append(opts.Networks, n)
	}
	opts.Env = lines(f.Env)
	for _, spec := range fields(f.Ports) {
		p, err := runtime.ParsePortSpec(spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		opts.Ports = append(opts.Ports, p)
	}
	for _, spec := range lines(f.Volumes) {
		v, err := runtime.ParseVolumeSpec(spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		opts.Volumes = append(opts.Volumes, v)
	}
	if err := errors.Join(errs...); err != nil {
		return opts, err
	}
	return opts, opts.Validate()
}

// parseNetworkLine parses "name [alias=a,b] [ip=x.x.x.x]".
func parseNetworkLine(l string) (runtime.NetworkAttachment, error) {
	parts := strings.Fields(l)
	n := runtime.NetworkAttachment{Name: parts[0]}
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		switch k {
		case "alias", "aliases":
			n.Aliases = append(n.Aliases, fields(v)...)
		case "ip":
			n.IP = v
		default:
			return n, fmt.Errorf("%w: network line %q: use name [alias=a,b] [ip=x.x.x.x]", runtime.ErrInvalid, l)
		}
	}
	return n, nil
}

// formFromOpts fills the form from create options (the edit form).
func formFromOpts(o runtime.CreateContainerOpts) containerForm {
	f := containerForm{
		Image: o.Image, Name: o.Name, Cmd: joinArgs(o.Cmd), Env: strings.Join(o.Env, "\n"),
		Pull: string(o.Pull), Start: o.Start,
		TTY: o.TTY, Interactive: o.Interactive, AutoRemove: o.AutoRemove, NoHealthcheck: o.NoHealthcheck, Privileged: o.Privileged,
		CPUs: o.CPUs, Memory: o.Memory, Hostname: o.Hostname, User: o.User,
		DNS: strings.Join(o.DNS, ", "), DNSSearch: strings.Join(o.DNSSearch, ", "), DNSOptions: strings.Join(o.DNSOptions, " "),
		Ulimits: strings.Join(o.Ulimits, "\n"), Restart: o.RestartPolicy, Entrypoint: joinArgs(o.Entrypoint), WorkDir: o.WorkDir,
		Labels: strings.Join(o.Labels, "\n"), ExtraHosts: strings.Join(o.ExtraHosts, ", "),
		CapAdd: strings.Join(o.CapAdd, ", "), CapDrop: strings.Join(o.CapDrop, ", "),
	}
	if f.Pull == "" {
		f.Pull = string(runtime.PullMissing)
	}
	var ports, vols, nets []string
	for _, p := range o.Ports {
		ports = append(ports, p.PortSpec())
	}
	for _, v := range o.Volumes {
		vols = append(vols, v.String())
	}
	f.Ports, f.Volumes = strings.Join(ports, "\n"), strings.Join(vols, "\n")
	for i, n := range o.Networks {
		if i == 0 {
			f.Network, f.NetworkAliases, f.NetworkIP = n.Name, strings.Join(n.Aliases, ", "), n.IP
			continue
		}
		l := n.Name
		if len(n.Aliases) > 0 {
			l += " alias=" + strings.Join(n.Aliases, ",")
		}
		if n.IP != "" {
			l += " ip=" + n.IP
		}
		nets = append(nets, l)
	}
	f.ExtraNetworks = strings.Join(nets, "\n")
	return f
}

// joinArgs renders arguments as splitArgs reads them.
func joinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\n\r\"'\\") {
			out[i] = a
			continue
		}
		out[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
	}
	return strings.Join(out, " ")
}

// lines splits a textarea into trimmed, non-empty lines.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// fields splits on newlines, commas and spaces.
func fields(s string) []string {
	out := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t' })
	if len(out) == 0 {
		return nil
	}
	return out
}

// splitArgs splits a command line into arguments, honoring single and double
// quotes and backslash escapes (inside double quotes and unquoted).
func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	var quote rune
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped, inArg = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inArg = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%w: unterminated quote in command", runtime.ErrInvalid)
	}
	if escaped {
		cur.WriteRune('\\')
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

// ---- images ----

type imagesView struct {
	Images []runtime.Image
	// Updates is what the update check found, by image reference; Scan
	// is nil without update checks.
	Updates map[string]updates.Image
	// UpdateCount: how many listed images have an update.
	UpdateCount int
	// CurrentTags lists, per repository with a superseded image, where
	// its tags point now ("latest → 9a233a6b05e1").
	CurrentTags map[string]string
	Scan        *updates.State
	Err         string
	Caps        runtime.Capabilities
	CSRF        string
	// Partial: rendered as an htmx partial, so it also updates the update
	// check in the page head out of band.
	Partial bool
}

type imagesPage struct {
	Images imagesView
}

// imagePullView is the "Pull image" page.
type imagePullView struct {
	Ref string
	Err string
}

func (s *Server) loadImages(r *http.Request) imagesView {
	v := imagesView{Caps: s.caps(), CSRF: sessionFrom(r).CSRF}
	imgs, err := s.rt.ListImages(r.Context())
	if err != nil {
		v.Err = userError(err)
	}
	// A failed container list leaves InUse to the engine's count.
	cs, _ := s.rt.ListContainers(r.Context(), runtime.ListContainersOpts{All: true})
	markImageUse(imgs, cs)
	v.Images = imgs
	v.CurrentTags = currentTags(imgs)
	if s.updates != nil {
		st := s.updates.State()
		v.Scan = &st
		v.Updates = map[string]updates.Image{}
		for _, img := range imgs {
			if u, ok := s.updates.Image(img.Ref()); ok && img.Tag != "<none>" {
				v.Updates[img.Ref()] = u
				if u.Available() {
					v.UpdateCount++
				}
			}
		}
	}
	return v
}

// currentTags returns, for each repository that has a superseded image,
// its tags and the images they point to now, e.g. "latest → 9a233a6b05e1".
func currentTags(imgs []runtime.Image) map[string]string {
	var out map[string]string
	for _, img := range imgs {
		if !img.Superseded() {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		if _, ok := out[img.Repository]; ok {
			continue
		}
		var tags []string
		for _, t := range imgs {
			if t.Repository == img.Repository && !t.Superseded() && t.Tag != "" && t.Tag != "<none>" {
				tags = append(tags, t.Tag+" → "+shortID(t.ID))
			}
		}
		out[img.Repository] = strings.Join(tags, ", ")
	}
	return out
}

// markImageUse sets InUse on each image row to the containers created
// from that reference. The engine's Containers count is per image ID, so
// it would mark every tag of an image (0.13.0 and latest) as used.
//
// A container listed by image ID (its tag has moved on or was removed)
// counts for the rows of that ID, one listed by digest for the rows of
// that repository and digest. An image the engine counts as used but
// that no container could be matched to keeps the engine's count on all
// its rows: never call an image unused that the engine says is used.
func markImageUse(imgs []runtime.Image, cs []runtime.Container) {
	for i := range imgs {
		imgs[i].InUse = 0
		for _, c := range cs {
			if containerUsesImage(c, imgs[i]) {
				imgs[i].InUse++
			}
		}
	}
	matched := map[string]bool{}
	for _, img := range imgs {
		if img.InUse > 0 {
			matched[img.ID] = true
		}
	}
	for i, img := range imgs {
		if img.Containers > 0 && !matched[img.ID] {
			imgs[i].InUse = img.Containers
		}
	}
}

// handleImageCheckUpdates starts checking all local images right away, as
// a job shown in the Activity tab and as a toast. With pull set, the job
// then pulls every update found (see pullUpdates). The automatic checks
// of the scanner are not recorded.
func (s *Server) handleImageCheckUpdates(w http.ResponseWriter, r *http.Request) {
	user := sessionFrom(r).Username
	pull := r.PostFormValue("pull") == "true" && s.caps().Pull
	kind, target := imageJobKind, "check for updates"
	if pull {
		kind, target = pullJobKind, "check for updates and pull"
	}
	var errMsg string
	var run func(context.Context) error
	switch {
	case s.updates == nil:
		errMsg = userError(runtime.ErrUnsupported)
	default:
		var ok bool
		if run, ok = s.updates.BeginCheck(); !ok {
			errMsg = "An update check is already running."
		}
	}
	if errMsg != "" {
		s.recordActivity(w, r, kind, target, "", errMsg, nil, !isHTMX(r))
	} else {
		s.log.Info("image update check started", "user", user, "pull", pull)
		s.jobs.Start(kind, target, user, func(ctx context.Context, progress func(string)) error {
			progress("Checking all local images for updates…")
			if err := run(ctx); err != nil {
				return fmt.Errorf("update check failed: %s", userError(err))
			}
			if pull {
				return s.pullUpdates(ctx, user, progress)
			}
			progress(updatesFound(len(s.updates.Updates())))
			return nil
		})
		activityChanged(w, r)
	}
	if !isHTMX(r) {
		http.Redirect(w, r, "/images", http.StatusSeeOther)
		return
	}
	s.renderImagesTable(w, r)
}

// updatesFound is the result line of an update check.
func updatesFound(n int) string {
	switch n {
	case 0:
		return "All images are up to date."
	case 1:
		return "1 image has an update."
	}
	return fmt.Sprintf("%d images have an update.", n)
}

func (s *Server) handleImages(w http.ResponseWriter, r *http.Request) {
	data := imagesPage{Images: s.loadImages(r)}
	s.render(w, "images", s.newPage(r, "Images", "images", data))
}

// renderImagesTable answers htmx with the images table and the update
// check state of the page head.
func (s *Server) renderImagesTable(w http.ResponseWriter, r *http.Request) {
	v := s.loadImages(r)
	v.Partial = true
	s.renderPartial(w, "images_table", v)
}

func (s *Server) handleImagesPartial(w http.ResponseWriter, r *http.Request) {
	s.renderImagesTable(w, r)
}

func (s *Server) renderPullPage(w http.ResponseWriter, r *http.Request, ref, errMsg string) {
	v := imagePullView{Ref: ref, Err: errMsg}
	s.render(w, "image_pull", s.newPage(r, "Pull image", "images", v))
}

func (s *Server) handleImagePullPage(w http.ResponseWriter, r *http.Request) {
	if !s.caps().Pull {
		http.NotFound(w, r)
		return
	}
	s.renderPullPage(w, r, "", "")
}

func (s *Server) handleImagePull(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.PostFormValue("ref"))
	user := sessionFrom(r).Username
	if !s.caps().Pull {
		http.NotFound(w, r)
		return
	}
	if err := runtime.ValidateImageRef(ref); err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.renderPullPage(w, r, ref, userError(err))
		return
	}
	s.log.Info("image pull started", "ref", ref, "user", user)
	s.jobs.Start(pullJobKind, ref, user, func(ctx context.Context, progress func(string)) error {
		return s.pullImage(ctx, ref, user, progress)
	})
	if isHTMX(r) {
		// The update buttons in the image table: the pull runs, its toast
		// shows it running and then how it ended.
		activityChanged(w, r)
		w.WriteHeader(http.StatusOK)
		return
	}
	// The images page shows the pull's toast when it loads.
	http.Redirect(w, r, "/images", http.StatusSeeOther)
}

// pullImage pulls ref and checks it for updates again.
func (s *Server) pullImage(ctx context.Context, ref, user string, progress func(string)) error {
	err := s.rt.PullImage(ctx, ref, progress)
	if err != nil {
		s.log.Warn("image pull failed", "ref", ref, "user", user, "error", err)
		return errors.New(userError(err))
	}
	s.log.Info("image pulled", "ref", ref, "user", user)
	if s.updates != nil {
		s.updates.Refresh(ctx, ref)
	}
	return nil
}

// pullUpdates pulls, one after the other, what the update check offers
// in the image table: the newer image of a rebuilt tag and the newest
// newer version of a repository. A failed pull does not stop the others.
func (s *Server) pullUpdates(ctx context.Context, user string, progress func(string)) error {
	type pull struct{ ref, why string }
	var pulls []pull
	seen := map[string]bool{}
	add := func(ref, why string) {
		if !seen[ref] {
			seen[ref] = true
			pulls = append(pulls, pull{ref, why})
		}
	}
	for _, u := range s.updates.Updates() {
		if u.DigestChanged() {
			add(u.Ref, "rebuilt in the registry")
		}
		if tags := u.NewerTags(); len(tags) > 0 {
			add(u.Repo()+":"+tags[0].Name, "newest "+tags[0].Kind+" version of "+u.Ref)
		}
	}
	if len(pulls) == 0 {
		progress("No updates found.")
		return nil
	}
	var failed []string
	for _, p := range pulls {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		progress(fmt.Sprintf("Pulling %s (%s)…", p.ref, p.why))
		if err := s.pullImage(ctx, p.ref, user, progress); err != nil {
			progress(fmt.Sprintf("Pulling %s failed: %v", p.ref, err))
			failed = append(failed, p.ref)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d pulls failed: %s", len(failed), len(pulls), strings.Join(failed, ", "))
	}
	progress("Pulled " + plural(len(pulls), "image") + ".")
	return nil
}

// imageResult ends an image action (Activity tab, toast) and answers with
// a fresh table (htmx) or a redirect to the list.
func (s *Server) imageResult(w http.ResponseWriter, r *http.Request, act *activity, msg, errMsg string, out []string) {
	act.finish(w, r, msg, errMsg, out, !isHTMX(r))
	if !isHTMX(r) {
		http.Redirect(w, r, "/images", http.StatusSeeOther)
		return
	}
	s.renderImagesTable(w, r)
}

// imageDetailResult answers an action sent from an image's detail page:
// end it and go to the page to; the toast shows the outcome.
func (s *Server) imageDetailResult(w http.ResponseWriter, r *http.Request, act *activity, msg, errMsg, to string) {
	act.finish(w, r, msg, errMsg, nil, true)
	redirect(w, r, to)
}

func (s *Server) handleImageTag(w http.ResponseWriter, r *http.Request) {
	source := r.PostFormValue("source")
	target := strings.TrimSpace(r.PostFormValue("target"))
	act := s.beginActivity(r, imageJobKind, "tag "+source+" → "+target)
	var err error
	if !s.caps().Tag {
		err = runtime.ErrUnsupported
	} else {
		err = s.rt.TagImage(r.Context(), source, target)
	}
	if err != nil {
		s.log.Warn("image tag failed", "source", source, "target", target, "error", err)
		if r.PostFormValue("view") == "detail" {
			s.imageDetailResult(w, r, act, "", userError(err), imageDetailURL(source))
			return
		}
		s.imageResult(w, r, act, "", userError(err), nil)
		return
	}
	s.log.Info("image tagged", "source", source, "target", target, "user", sessionFrom(r).Username)
	if r.PostFormValue("view") == "detail" {
		s.imageDetailResult(w, r, act, fmt.Sprintf("Tagged %s as %s.", source, target), "", imageDetailURL(source))
		return
	}
	s.imageResult(w, r, act, fmt.Sprintf("Tagged %s as %s.", source, target), "", nil)
}

func (s *Server) handleImageDelete(w http.ResponseWriter, r *http.Request) {
	ref := r.PostFormValue("ref")
	force := r.PostFormValue("force") == "true"
	act := s.beginActivity(r, imageJobKind, "delete "+ref)
	if err := s.rt.RemoveImage(r.Context(), ref, force); err != nil {
		s.log.Warn("image delete failed", "ref", ref, "error", err)
		msg := userError(err)
		if errors.Is(err, runtime.ErrConflict) {
			msg += " The image is used by a container; delete the container first, or refresh the list and delete again to remove it anyway."
		}
		if r.PostFormValue("view") == "detail" {
			s.imageDetailResult(w, r, act, "", msg, imageDetailURL(ref))
			return
		}
		s.imageResult(w, r, act, "", msg, nil)
		return
	}
	s.log.Info("image deleted", "ref", ref, "force", force, "user", sessionFrom(r).Username)
	if s.updates != nil {
		s.updates.Refresh(r.Context(), ref)
	}
	if r.PostFormValue("view") == "detail" {
		s.imageDetailResult(w, r, act, fmt.Sprintf("Deleted image %s.", ref), "", "/images")
		return
	}
	s.imageResult(w, r, act, fmt.Sprintf("Deleted image %s.", ref), "", nil)
}

// handleImagePrune removes every image no container uses
// (image prune --all).
func (s *Server) handleImagePrune(w http.ResponseWriter, r *http.Request) {
	act := s.beginActivity(r, imageJobKind, "prune --all")
	out, err := s.rt.PruneImages(r.Context())
	if err != nil {
		s.log.Warn("image prune failed", "error", err)
		s.imageResult(w, r, act, "", userError(err), nil)
		return
	}
	s.log.Info("images pruned", "user", sessionFrom(r).Username)
	s.imageResult(w, r, act, "Pruned unused images.", "", lines(out))
}

// ---- volumes ----

type volumeRow struct {
	runtime.Volume
	UsedBy []string // names of the containers mounting the volume
	InUse  bool     // a running container mounts it
}

type volumesView struct {
	Volumes []volumeRow
	Err     string
	CSRF    string
	Backup  bool // volumes can be selected for a backup
	Files   bool // the file browser is available
}

type volumeForm struct {
	Name, Driver, Options, Labels string
	// Type, Device and O are the common driver options (--opt type=… etc.),
	// which have their own fields.
	Type, Device, O string
}

// AdvancedChanged reports whether the collapsed options section has input.
func (f volumeForm) AdvancedChanged() bool { return f.Options != "" || f.Labels != "" }

// driverOpts joins the type/device/o fields and the additional options
// textarea into key=value driver options. A key set both in its own field
// and in the textarea is an error, not a silent override.
func (f volumeForm) driverOpts() ([]string, error) {
	var out []string
	set := map[string]bool{}
	for _, kv := range [][2]string{{"type", f.Type}, {"device", f.Device}, {"o", f.O}} {
		if v := strings.TrimSpace(kv[1]); v != "" {
			out = append(out, kv[0]+"="+v)
			set[kv[0]] = true
		}
	}
	for _, l := range lines(f.Options) {
		k, _, _ := strings.Cut(l, "=")
		if k = strings.TrimSpace(k); set[k] {
			return nil, fmt.Errorf("%w: driver option %q is set twice", runtime.ErrInvalid, k)
		}
		out = append(out, l)
	}
	return out, nil
}

type volumesPage struct {
	Volumes volumesView
	// PruneAnonymous: prune can be limited to anonymous volumes.
	PruneAnonymous bool
}

// volumeNewView is the "Create volume" page.
type volumeNewView struct {
	Form    volumeForm
	Err     string // error from the create form
	Drivers []string
	// Back is the page before the form: the "Create Volume" chooser when a
	// volume can also be restored from a backup, else the volume list.
	Back string
}

type volumeDetailView struct {
	Name    string
	Volume  *volumeRow
	Info    volumeInfo
	Users   []runtime.Container // the containers mounting the volume
	Inspect string
	Err     string
	CSRF    string
	Backup  bool
	Files   bool
}

// volumesSupported answers 404 if the runtime has no volume support.
func (s *Server) volumesSupported(w http.ResponseWriter, r *http.Request) bool {
	if !s.caps().Volumes {
		http.NotFound(w, r)
		return false
	}
	return true
}

// volumeUsers maps volume names to the containers that mount them. A failed
// container listing only leaves the "used by" information empty.
func (s *Server) volumeUsers(ctx context.Context) map[string][]string {
	users, _ := s.volumeUsage(ctx)
	return users
}

// volumeUsage is volumeUsers plus the volumes a running container mounts.
func (s *Server) volumeUsage(ctx context.Context) (users map[string][]string, running map[string]bool) {
	users, running = map[string][]string{}, map[string]bool{}
	cs, _ := s.rt.ListContainers(ctx, runtime.ListContainersOpts{All: true})
	for _, c := range cs {
		for _, m := range c.Mounts {
			users[m] = append(users[m], c.Name)
			if c.State.IsRunning() {
				running[m] = true
			}
		}
	}
	return users, running
}

func (s *Server) loadVolumes(r *http.Request) volumesView {
	v := volumesView{CSRF: sessionFrom(r).CSRF, Backup: s.caps().VolumeBackup, Files: s.caps().VolumeFiles}
	vols, err := s.rt.ListVolumes(r.Context())
	if err != nil {
		v.Err = userError(err)
		return v
	}
	users, running := s.volumeUsage(r.Context())
	for _, vol := range vols {
		v.Volumes = append(v.Volumes, volumeRow{Volume: vol, UsedBy: users[vol.Name], InUse: running[vol.Name]})
	}
	return v
}

func (s *Server) handleVolumes(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	data := volumesPage{Volumes: s.loadVolumes(r), PruneAnonymous: s.caps().PruneAnonymous}
	s.render(w, "volumes", s.newPage(r, "Volumes", "volumes", data))
}

func (s *Server) renderVolumeNew(w http.ResponseWriter, r *http.Request, f volumeForm, formErr string) {
	v := volumeNewView{Form: f, Err: formErr, Drivers: s.caps().VolumeDrivers, Back: "/volumes"}
	if s.canRestore() {
		v.Back = "/volumes/new"
	}
	s.render(w, "volume_new", s.newPage(r, "Create volume", "volumes", v))
}

// canRestore tells whether volumes can be created from a backup file.
func (s *Server) canRestore() bool {
	return s.caps().VolumeBackup && s.uploads != nil
}

// handleVolumeNew asks how to create the volume: from scratch or from a
// backup file. Without restore there is one way, and the form shows at once.
func (s *Server) handleVolumeNew(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	if !s.canRestore() {
		s.renderVolumeNew(w, r, volumeForm{}, "")
		return
	}
	s.render(w, "volume_choose", s.newPage(r, "Create volume", "volumes", nil))
}

// handleVolumeScratch shows the empty create form.
func (s *Server) handleVolumeScratch(w http.ResponseWriter, r *http.Request) {
	if s.volumesSupported(w, r) {
		s.renderVolumeNew(w, r, volumeForm{}, "")
	}
}

func (s *Server) handleVolumesPartial(w http.ResponseWriter, r *http.Request) {
	if s.volumesSupported(w, r) {
		s.renderPartial(w, "volumes_table", s.loadVolumes(r))
	}
}

func (s *Server) handleVolumeDetail(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	name := r.PathValue("name")
	v := volumeDetailView{Name: name, CSRF: sessionFrom(r).CSRF, Backup: s.caps().VolumeBackup, Files: s.caps().VolumeFiles}
	for _, row := range s.loadVolumes(r).Volumes {
		if row.Name == name {
			v.Volume = &row
		}
	}
	raw, err := s.rt.InspectVolume(r.Context(), name)
	if err != nil {
		v.Err = userError(err)
	} else {
		v.Inspect = prettyJSON(raw)
		v.Info = parseVolumeInfo(raw)
	}
	if v.Volume != nil && len(v.Volume.UsedBy) > 0 {
		v.Users = containersNamed(r, s.rt, v.Volume.UsedBy)
	}
	if v.Volume == nil && v.Inspect == "" {
		w.WriteHeader(http.StatusNotFound)
		if v.Err == "" {
			v.Err = "Volume " + name + " not found."
		}
	}
	s.render(w, "volume_detail", s.newPage(r, "Volume "+name, "volumes", v))
}

func (s *Server) handleVolumeCreate(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	f := volumeForm{
		Name:    strings.TrimSpace(r.PostFormValue("name")),
		Driver:  r.PostFormValue("driver"),
		Options: r.PostFormValue("options"),
		Labels:  r.PostFormValue("labels"),
		Type:    strings.TrimSpace(r.PostFormValue("opt_type")),
		Device:  strings.TrimSpace(r.PostFormValue("opt_device")),
		O:       strings.TrimSpace(r.PostFormValue("opt_o")),
	}
	driverOpts, err := f.driverOpts()
	var name string
	opts := runtime.CreateVolumeOpts{Name: f.Name, Driver: f.Driver, Options: driverOpts, Labels: lines(f.Labels)}
	if err == nil {
		name, err = s.rt.CreateVolume(r.Context(), opts)
	}
	if err != nil {
		s.log.Warn("volume create failed", "name", f.Name, "user", sessionFrom(r).Username, "error", err)
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.renderVolumeNew(w, r, f, userError(err))
		return
	}
	s.log.Info("volume created", "name", name, "driver", opts.Driver, "user", sessionFrom(r).Username)
	if f.Name == "" {
		name = shortID(name)
	}
	s.recordActivity(w, r, volumeJobKind, "create "+name, fmt.Sprintf("Volume %s created.", name), "", nil, true)
	redirect(w, r, "/volumes")
}

// volumeResult records a volume action in the Activity tab and answers
// with a fresh table (htmx) or a redirect to the list.
func (s *Server) volumeResult(w http.ResponseWriter, r *http.Request, act *activity, msg, errMsg string, out []string) {
	act.finish(w, r, msg, errMsg, out, !isHTMX(r))
	if !isHTMX(r) {
		http.Redirect(w, r, "/volumes", http.StatusSeeOther)
		return
	}
	s.renderPartial(w, "volumes_table", s.loadVolumes(r))
}

func (s *Server) handleVolumeDelete(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	name := r.PostFormValue("name")
	act := s.beginActivity(r, volumeJobKind, "delete "+name)
	err := s.rt.RemoveVolume(r.Context(), name, false)
	var msg, errMsg string
	if err != nil {
		s.log.Warn("volume delete failed", "name", name, "error", err)
		errMsg = userError(err)
		if errors.Is(err, runtime.ErrConflict) {
			errMsg += " The volume is used by a container; delete the container first."
		}
	} else {
		s.log.Info("volume deleted", "name", name, "user", sessionFrom(r).Username)
		msg = fmt.Sprintf("Deleted volume %s.", name)
	}
	if r.PostFormValue("view") == "detail" {
		// Back to the detail page on failure, to the list once it is gone.
		act.finish(w, r, msg, errMsg, nil, true)
		to := "/volumes"
		if err != nil {
			to = "/volumes/" + url.PathEscape(name)
		}
		redirect(w, r, to)
		return
	}
	s.volumeResult(w, r, act, msg, errMsg, nil)
}

func (s *Server) handleVolumePrune(w http.ResponseWriter, r *http.Request) {
	if !s.volumesSupported(w, r) {
		return
	}
	all := r.PostFormValue("all") == "on" || !s.caps().PruneAnonymous
	target := "prune"
	if all && s.caps().PruneAnonymous {
		target += " --all"
	}
	act := s.beginActivity(r, volumeJobKind, target)
	out, err := s.rt.PruneVolumes(r.Context(), all)
	if err != nil {
		s.log.Warn("volume prune failed", "all", all, "error", err)
		s.volumeResult(w, r, act, "", userError(err), nil)
		return
	}
	s.log.Info("volumes pruned", "all", all, "user", sessionFrom(r).Username)
	s.volumeResult(w, r, act, "Pruned unused volumes.", "", lines(out))
}
