// Package jobs runs long operations (image pulls) in the background so they
// outlive the HTTP request that started them, and records their progress.
// Short operations that finish within the request can be recorded as
// finished jobs, so the UI shows them in the same activity list.
//
// The manager keeps the newest MaxHistory jobs; with Persist, the finished
// ones are saved to a file and loaded again on the next start.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

type Status string

const (
	Running   Status = "running"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
)

const maxLines = 200

// MaxHistory is how many jobs a manager keeps. When there are more, the
// oldest finished jobs are dropped; running jobs are always kept.
const MaxHistory = 100

// Job is a snapshot of a background operation.
type Job struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`   // e.g. "pull"
	Target   string    `json:"target"` // e.g. the image reference
	Owner    string    `json:"owner"`  // user who started it
	Status   Status    `json:"status"`
	Lines    []string  `json:"lines,omitempty"`
	Error    string    `json:"error,omitempty"`
	Msg      string    `json:"msg,omitempty"` // the result of a job that succeeded
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`

	seq  uint64 // creation order; clock resolution can make Started equal
	done uint64 // finish order, 0 while running
}

func (j Job) Done() bool { return j.Status != Running }

// Seq is the job's creation order within its manager: a later job has a
// higher Seq even when the clock gives both the same Started time.
func (j Job) Seq() uint64 { return j.seq }

// DoneSeq is the job's finish order within its manager, 0 while it runs:
// a job that finished later has a higher DoneSeq.
func (j Job) DoneSeq() uint64 { return j.done }

// Func is the work a job performs; it reports progress lines via progress.
type Func func(ctx context.Context, progress func(line string)) error

type Manager struct {
	ctx     context.Context
	mu      sync.Mutex
	jobs    map[string]*Job
	seq     uint64
	doneSeq uint64
	wg      sync.WaitGroup

	// Persistence (see Persist): path is the file, gen counts the changes
	// of finished jobs under mu, saved is the gen last written under saveMu.
	path   string
	onErr  func(error)
	gen    uint64
	saveMu sync.Mutex
	saved  uint64
}

// NewManager creates a manager whose jobs are cancelled when ctx is done.
func NewManager(ctx context.Context) *Manager {
	return &Manager{ctx: ctx, jobs: map[string]*Job{}}
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Run is a job that runs, from Begin until Finish: an operation the
// caller performs itself, such as one that finishes within an HTTP
// request, shown as running meanwhile.
type Run struct {
	m *Manager
	j *Job
}

// Begin stores a running job for an operation the caller performs; it
// ends with the Run's Finish. Until then the job counts as running.
func (m *Manager) Begin(kind, target, owner string) *Run {
	j := &Job{ID: newID(), Kind: kind, Target: target, Owner: owner, Status: Running, Started: time.Now()}
	m.mu.Lock()
	m.seq++
	j.seq = m.seq
	m.jobs[j.ID] = j
	m.prune()
	m.mu.Unlock()
	return &Run{m: m, j: j}
}

// Job returns a snapshot of the job.
func (r *Run) Job() Job {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	return r.j.copy()
}

// SetTarget changes what the job acts on, e.g. to the ID of a container
// that had no name until the job created it.
func (r *Run) SetTarget(target string) {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	r.j.Target = target
}

// Progress adds an output line to the job.
func (r *Run) Progress(line string) {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	r.j.Lines = append(r.j.Lines, line)
	if len(r.j.Lines) > maxLines {
		r.j.Lines = r.j.Lines[len(r.j.Lines)-maxLines:]
	}
}

// Finish ends the job: it failed with err, or succeeded with the result
// msg (may be empty) if err is nil. lines are added to its output. A
// second Finish changes nothing.
func (r *Run) Finish(msg string, lines []string, err error) Job {
	return r.finish(msg, lines, err, false)
}

func (r *Run) finish(msg string, lines []string, err error, instant bool) Job {
	m, j := r.m, r.j
	m.mu.Lock()
	if j.Done() {
		c := j.copy()
		m.mu.Unlock()
		return c
	}
	j.Lines = append(j.Lines, lines...)
	if len(j.Lines) > maxLines {
		j.Lines = j.Lines[len(j.Lines)-maxLines:]
	}
	j.Finished = time.Now()
	if instant {
		j.Started = j.Finished
	}
	m.doneSeq++
	j.done = m.doneSeq
	if err != nil {
		j.Status, j.Error = Failed, err.Error()
	} else {
		j.Status, j.Msg = Succeeded, msg
	}
	m.prune()
	c := j.copy()
	gen, done := m.changed()
	m.mu.Unlock()
	m.save(gen, done)
	return c
}

// Start runs fn in the background as a job.
func (m *Manager) Start(kind, target, owner string, fn Func) Job {
	run := m.Begin(kind, target, owner)
	snapshot := run.Job()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := fn(m.ctx, run.Progress)
		run.Finish("", nil, err)
	}()
	return snapshot
}

// Record stores an operation that already finished: it failed with err, or
// succeeded if err is nil. lines are kept as its output.
func (m *Manager) Record(kind, target, owner string, lines []string, err error) Job {
	return m.Begin(kind, target, owner).finish("", lines, err, true)
}

// LastSeq is the Seq of the job created last, 0 if there is none.
func (m *Manager) LastSeq() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq
}

func (m *Manager) Get(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	return j.copy(), true
}

// List returns jobs of the given kinds, newest first.
func (m *Manager) List(kinds ...string) []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if slices.Contains(kinds, j.Kind) {
			out = append(out, j.copy())
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].seq > out[b].seq })
	return out
}

// LastDone is the DoneSeq of the job that finished last, 0 if none did.
func (m *Manager) LastDone() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.doneSeq
}

// FinishedSince returns the jobs of owner and the given kinds that
// finished after the job with DoneSeq after, in the order they finished.
func (m *Manager) FinishedSince(after uint64, owner string, kinds ...string) []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if j.done > after && j.Owner == owner && slices.Contains(kinds, j.Kind) {
			out = append(out, j.copy())
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].done < out[b].done })
	return out
}

// AnyRunning reports whether a job of the given kinds runs.
func (m *Manager) AnyRunning(kinds ...string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if !j.Done() && slices.Contains(kinds, j.Kind) {
			return true
		}
	}
	return false
}

// Wait blocks until all running jobs have returned.
func (m *Manager) Wait() { m.wg.Wait() }

// prune drops the oldest finished jobs beyond MaxHistory; m.mu is held.
func (m *Manager) prune() {
	if len(m.jobs) <= MaxHistory {
		return
	}
	var finished []*Job
	for _, j := range m.jobs {
		if j.Done() {
			finished = append(finished, j)
		}
	}
	sort.Slice(finished, func(a, b int) bool { return finished[a].seq < finished[b].seq })
	for _, j := range finished {
		if len(m.jobs) <= MaxHistory {
			break
		}
		delete(m.jobs, j.ID)
	}
}

func (j *Job) copy() Job {
	c := *j
	c.Lines = append([]string(nil), j.Lines...)
	return c
}

// ---- persistence ----

const fileVersion = 1

type file struct {
	Version int   `json:"version"`
	Jobs    []Job `json:"jobs"` // oldest first
}

// Persist loads the finished jobs saved in path, if it exists, and saves
// them there from now on, after each job that finishes or is recorded;
// onErr (may be nil) is called when saving fails. Call it before starting
// jobs. A file that cannot be read or parsed is an error; the manager then
// starts empty but still saves to path.
func (m *Manager) Persist(path string, onErr func(error)) error {
	m.mu.Lock()
	m.path, m.onErr = path, onErr
	m.mu.Unlock()

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if f.Version != fileVersion {
		return fmt.Errorf("%s: unknown version %d", path, f.Version)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range f.Jobs {
		j := f.Jobs[i]
		if j.ID == "" || !j.Done() {
			continue // only finished jobs are saved
		}
		if _, dup := m.jobs[j.ID]; dup {
			continue
		}
		m.seq++
		j.seq = m.seq
		m.doneSeq++
		j.done = m.doneSeq
		m.jobs[j.ID] = &j
	}
	m.prune()
	return nil
}

// changed counts a change of the finished jobs; m.mu is held. It returns
// the change and the finished jobs to save, oldest first, or no jobs
// without a file.
func (m *Manager) changed() (uint64, []Job) {
	if m.path == "" {
		return 0, nil
	}
	m.gen++
	done := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		if j.Done() {
			done = append(done, j.copy())
		}
	}
	sort.Slice(done, func(a, b int) bool { return done[a].seq < done[b].seq })
	return m.gen, done
}

// save writes the jobs of change gen unless a later change was written.
func (m *Manager) save(gen uint64, done []Job) {
	if gen == 0 {
		return
	}
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	if gen <= m.saved {
		return
	}
	m.saved = gen
	m.mu.Lock()
	path, onErr := m.path, m.onErr
	m.mu.Unlock()
	if err := writeFile(path, file{Version: fileVersion, Jobs: done}); err != nil && onErr != nil {
		onErr(err)
	}
}

// writeFile replaces path atomically: a reader sees the old or the new
// file. CreateTemp makes it readable by the owner only; it holds user
// names and command output.
func writeFile(path string, f file) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // after a successful rename it is gone
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
