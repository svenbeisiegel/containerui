package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/svenbeisiegel/containerui/internal/imagearchive"
	"github.com/svenbeisiegel/containerui/internal/runtime"
	"github.com/svenbeisiegel/containerui/internal/volbackup"
)

// ---- import of images from an uploaded archive ----
//
// The archive is uploaded in chunks, so that the body limit of a reverse
// proxy does not matter and an interrupted upload goes on where it stopped.
// It is then read once (imagearchive.Read), which takes a while for a large
// file and so happens in the background. The page then shows the images in
// it, and a job loads those chosen into the engine.

const (
	// importChunk is the largest chunk taken. The upload script sends
	// smaller ones when a proxy refuses this size.
	importChunk = 8 << 20
	// importChunkTime is how long a chunk may take to arrive.
	importChunkTime = 15 * time.Minute
)

// importUpload describes an uploaded archive.
type importUpload struct {
	ID       string    `json:"id"`
	Owner    string    `json:"owner"`
	FileName string    `json:"fileName"`
	Size     int64     `json:"size"`
	Started  time.Time `json:"started"`
	// Archive is what is in it, once it was read; Err is why it could not
	// be read.
	Archive *imagearchive.Archive `json:"archive,omitempty"`
	Err     string                `json:"err,omitempty"`
}

// importStore keeps uploaded archives until they are imported, one folder
// per upload: upload.json with its description, archive with the file until
// it was read, and files with what was in it.
type importStore struct {
	dir string

	mu      sync.Mutex
	locks   map[string]*sync.Mutex // serialize the chunks of an upload
	reading map[string]*importReading
	busy    map[string]bool // being imported
}

// importReading is an archive being read.
type importReading struct {
	done   atomic.Int64 // bytes of the file read
	cancel context.CancelFunc
}

func newImportStore(dir string) *importStore {
	u := &importStore{dir: dir, locks: map[string]*sync.Mutex{}, reading: map[string]*importReading{}, busy: map[string]bool{}}
	u.sweep(time.Now())
	return u
}

func (u *importStore) path(id string, name ...string) string {
	return filepath.Join(append([]string{u.dir, id}, name...)...)
}

// sweep removes uploads older than uploadMaxAge that nothing works on.
func (u *importStore) sweep(now time.Time) {
	entries, err := os.ReadDir(u.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !uploadIDRe.MatchString(e.Name()) {
			continue
		}
		var started time.Time
		if st, ok := u.describe(e.Name()); ok {
			started = st.Started
		} else if info, err := e.Info(); err == nil {
			started = info.ModTime()
		}
		u.mu.Lock()
		used := u.busy[e.Name()] || u.reading[e.Name()] != nil
		u.mu.Unlock()
		if !used && now.Sub(started) > uploadMaxAge {
			u.remove(e.Name())
		}
	}
}

// create starts an upload.
func (u *importStore) create(fileName, owner string, size int64) (*importUpload, error) {
	u.sweep(time.Now())
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	st := &importUpload{ID: hex.EncodeToString(b), Owner: owner, FileName: fileName, Size: size, Started: time.Now()}
	if err := os.MkdirAll(u.path(st.ID), 0o700); err != nil {
		return nil, err
	}
	if err := u.save(st); err != nil {
		u.remove(st.ID)
		return nil, err
	}
	return st, nil
}

// save writes the description, replacing the old one at once. A discarded
// upload has no folder any more and stays gone.
func (u *importStore) save(st *importUpload) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := u.path(st.ID, "upload.json.new")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, u.path(st.ID, "upload.json"))
}

func (u *importStore) describe(id string) (*importUpload, bool) {
	var st importUpload
	b, err := os.ReadFile(u.path(id, "upload.json"))
	if err != nil || json.Unmarshal(b, &st) != nil || st.ID != id {
		return nil, false
	}
	return &st, true
}

// load returns the upload id of owner, unless it is being imported.
func (u *importStore) load(id, owner string) (*importUpload, bool) {
	if !uploadIDRe.MatchString(id) {
		return nil, false
	}
	u.mu.Lock()
	busy := u.busy[id]
	u.mu.Unlock()
	if busy {
		return nil, false
	}
	st, ok := u.describe(id)
	if !ok || st.Owner != owner || time.Since(st.Started) > uploadMaxAge {
		return nil, false
	}
	return st, true
}

// list returns the uploads of owner, newest first.
func (u *importStore) list(owner string) []*importUpload {
	entries, _ := os.ReadDir(u.dir)
	var out []*importUpload
	for _, e := range entries {
		if st, ok := u.load(e.Name(), owner); ok {
			out = append(out, st)
		}
	}
	slices.SortFunc(out, func(a, b *importUpload) int { return b.Started.Compare(a.Started) })
	return out
}

// remove deletes an upload and stops reading it.
func (u *importStore) remove(id string) {
	u.mu.Lock()
	if r := u.reading[id]; r != nil {
		r.cancel()
	}
	delete(u.locks, id)
	u.mu.Unlock()
	_ = os.RemoveAll(u.path(id))
}

// received is how many bytes of an upload have arrived.
func (u *importStore) received(id string) int64 {
	info, err := os.Stat(u.path(id, "archive"))
	if err != nil {
		return 0
	}
	return info.Size()
}

// complete reports whether the whole file has arrived.
func (u *importStore) complete(st *importUpload) bool {
	return st.Archive != nil || st.Err != "" || u.received(st.ID) == st.Size
}

// errOutOfStep is a chunk that does not continue what has arrived.
var errOutOfStep = errors.New("the chunk does not continue the upload")

// add appends the chunk [start, end) of the file. A chunk that has arrived
// already is taken as sent, since its answer may have been lost. One that
// fails is undone, so that it can be sent again.
func (u *importStore) add(id string, start, end int64, body io.Reader) error {
	u.mu.Lock()
	l := u.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		u.locks[id] = l
	}
	u.mu.Unlock()
	l.Lock()
	defer l.Unlock()

	switch have := u.received(id); {
	case have == end:
		return nil
	case have != start:
		return errOutOfStep
	}
	// Not O_APPEND: Windows cannot truncate a file opened that way.
	f, err := os.OpenFile(u.path(id, "archive"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		_ = f.Close()
		return err
	}
	n, err := io.Copy(f, io.LimitReader(body, end-start))
	if err == nil && n != end-start {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		_ = f.Truncate(start)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// countReader counts what is read through it.
type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// readImport starts reading a complete upload in the background unless that
// happens already. It starts over after a restart of ContainerUI.
func (s *Server) readImport(st *importUpload) *importReading {
	u := s.imports
	u.mu.Lock()
	defer u.mu.Unlock()
	if r := u.reading[st.ID]; r != nil {
		return r
	}
	// It may have finished since st was loaded.
	if now, ok := u.describe(st.ID); !ok || now.Archive != nil || now.Err != "" {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &importReading{cancel: cancel}
	u.reading[st.ID] = r
	go func() {
		defer cancel()
		start := time.Now()
		a, err := u.readArchive(ctx, st, r)
		done := *st
		if done.Archive = a; err != nil {
			done.Err = userError(err)
			s.log.Warn("image archive rejected", "file", st.FileName, "user", st.Owner, "error", err)
		} else {
			s.log.Info("image archive read", "file", st.FileName, "bytes", st.Size, "format", a.Format, "images", len(a.Images), "user", st.Owner, "took", time.Since(start).Round(time.Millisecond))
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		delete(u.reading, st.ID)
		if ctx.Err() != nil { // discarded meanwhile: also what was staged since
			_ = os.RemoveAll(u.path(st.ID))
			return
		}
		if serr := u.save(&done); serr != nil {
			s.log.Error("image archive: cannot keep what was read", "file", st.FileName, "error", serr)
			return
		}
		_ = os.Remove(u.path(st.ID, "archive"))
	}()
	return r
}

func (u *importStore) readArchive(ctx context.Context, st *importUpload, r *importReading) (*imagearchive.Archive, error) {
	dir := u.path(st.ID, "files")
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.Open(u.path(st.ID, "archive"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return imagearchive.Read(ctx, countReader{f, &r.done}, dir, st.FileName)
}

// imageLoader answers 404 if the runtime cannot load images.
func (s *Server) imageLoader(w http.ResponseWriter, r *http.Request) (runtime.ImageLoader, bool) {
	l, ok := s.rt.(runtime.ImageLoader)
	if !ok || !s.caps().ImageLoad {
		http.NotFound(w, r)
		return nil, false
	}
	return l, true
}

// ---- upload ----

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// handleImageImportStart starts an upload of the form's name and size.
func (s *Server) handleImageImportStart(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.imageLoader(w, r); !ok {
		return
	}
	user := sessionFrom(r).Username
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(r.PostFormValue("name")), `\`, "/"))
	size, err := strconv.ParseInt(r.PostFormValue("size"), 10, 64)
	switch {
	case name == "" || name == "." || name == "/" || len(name) > 255:
		jsonError(w, http.StatusUnprocessableEntity, "Choose an image archive.")
		return
	case err != nil || size <= 0:
		jsonError(w, http.StatusUnprocessableEntity, "The file is empty.")
		return
	}
	st, err := s.imports.create(name, user, size)
	if err != nil {
		s.log.Error("image upload cannot start", "file", name, "user", user, "error", err)
		jsonError(w, http.StatusInternalServerError, userError(err))
		return
	}
	s.log.Info("image upload started", "file", name, "bytes", size, "user", user)
	writeJSON(w, http.StatusCreated, map[string]any{
		"upload": "/images/import/upload/" + st.ID, "discard": "/images/import/" + st.ID + "/discard",
		"next": "/images/import/" + st.ID, "chunk": importChunk,
	})
}

var contentRangeRe = regexp.MustCompile(`^bytes (\d{1,18})-(\d{1,18})/(\d{1,18})$`)

// handleImageImportChunk takes a chunk of an upload; Content-Range says
// which. One that does not continue the upload is answered with 416 and the
// number of bytes that have arrived, where the script goes on.
func (s *Server) handleImageImportChunk(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.imageLoader(w, r); !ok {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(importChunkTime))
	_ = rc.SetWriteDeadline(time.Now().Add(importChunkTime + time.Minute))
	st, ok := s.imports.load(r.PathValue("id"), sessionFrom(r).Username)
	if !ok {
		jsonError(w, http.StatusNotFound, "The upload is gone. Start it again.")
		return
	}
	m := contentRangeRe.FindStringSubmatch(r.Header.Get("Content-Range"))
	if m == nil {
		jsonError(w, http.StatusBadRequest, "The chunk does not say where it belongs.")
		return
	}
	start, _ := strconv.ParseInt(m[1], 10, 64)
	last, _ := strconv.ParseInt(m[2], 10, 64)
	total, _ := strconv.ParseInt(m[3], 10, 64)
	end := last + 1
	switch {
	case total != st.Size || start >= end || end > total:
		jsonError(w, http.StatusBadRequest, "The chunk does not belong to this file.")
		return
	case end-start > importChunk:
		jsonError(w, http.StatusRequestEntityTooLarge, "The chunk is too large.")
		return
	}
	if s.imports.complete(st) { // the answer to the last chunk was lost
		w.WriteHeader(http.StatusNoContent)
		return
	}
	switch err := s.imports.add(st.ID, start, end, r.Body); {
	case errors.Is(err, errOutOfStep):
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(s.imports.received(st.ID), 10))
		jsonError(w, http.StatusRequestedRangeNotSatisfiable, "The chunk does not continue the upload.")
		return
	case err != nil:
		s.log.Warn("image upload: chunk failed", "file", st.FileName, "start", start, "user", st.Owner, "error", err)
		msg := "The server could not store the file: " + userError(err)
		if errors.Is(err, io.ErrUnexpectedEOF) {
			msg = "The connection was interrupted."
		}
		jsonError(w, http.StatusInternalServerError, msg)
		return
	}
	if s.imports.complete(st) {
		s.log.Info("image upload finished", "file", st.FileName, "bytes", st.Size, "user", st.Owner)
		s.readImport(st)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- pages ----

// imageImportView is the import page: the upload form with the uploads that
// wait (Upload nil), an archive being read (Reading), or its images (Rows).
type imageImportView struct {
	Err     string
	CSRF    string
	Waiting []waitingImport
	Upload  *importUpload
	Reading bool
	Percent int // of the file read
	Rows    []importRow
	// Platform is what the engine runs, "" if it did not say.
	Platform string
}

type waitingImport struct {
	*importUpload
	Complete bool
}

// importRow is an image of an archive and how to import it.
type importRow struct {
	Index    int
	Image    imagearchive.Image
	Selected bool
	Platform string // of the variant to import
	Native   bool   // the archive has the engine's platform
	Tags     string // one per line
	// Moves are the tags that point to another image now, Same those that
	// point to this one already.
	Moves []string
	Same  []string
	Err   string

	variant imagearchive.Variant
	tags    []string // normalized
}

// Size is the size of the chosen variant in the archive.
func (r importRow) Size() int64 { return r.variant.Size() }

// Lines is the height of the tags' input.
func (r importRow) Lines() int { return min(max(strings.Count(r.Tags, "\n")+1, 1), 6) }

func (s *Server) renderImport(w http.ResponseWriter, r *http.Request, v imageImportView) {
	v.CSRF = sessionFrom(r).CSRF
	if v.Upload == nil {
		for _, st := range s.imports.list(sessionFrom(r).Username) {
			v.Waiting = append(v.Waiting, waitingImport{st, s.imports.complete(st)})
		}
	}
	s.render(w, "image_import", s.newPage(r, "Import images", "images", v))
}

func (s *Server) handleImageImportPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.imageLoader(w, r); ok {
		s.renderImport(w, r, imageImportView{})
	}
}

func (s *Server) loadImport(w http.ResponseWriter, r *http.Request) (*importUpload, bool) {
	st, ok := s.imports.load(r.PathValue("id"), sessionFrom(r).Username)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		s.renderImport(w, r, imageImportView{Err: "The uploaded archive is gone (imported, discarded or older than 24 hours). Upload it again."})
		return nil, false
	}
	if !s.imports.complete(st) {
		w.WriteHeader(http.StatusConflict)
		s.renderImport(w, r, imageImportView{Err: "The upload of " + st.FileName + " was interrupted. Upload it again."})
		return nil, false
	}
	return st, true
}

// handleImageImportReview shows what is in an uploaded archive, or how far
// reading it is.
func (s *Server) handleImageImportReview(w http.ResponseWriter, r *http.Request) {
	if id := r.PathValue("id"); !uploadIDRe.MatchString(id) {
		// The image of a repository called import.
		r.SetPathValue("ref", "import/"+id)
		s.handleImageDetail(w, r)
		return
	}
	if _, ok := s.imageLoader(w, r); !ok {
		return
	}
	st, ok := s.loadImport(w, r)
	if !ok {
		return
	}
	v := imageImportView{Upload: st, Err: st.Err}
	if st.Archive == nil && st.Err == "" {
		if rd := s.readImport(st); rd != nil {
			v.Reading, v.Percent = true, int(rd.done.Load()*100/st.Size)
		} else if st, ok = s.loadImport(w, r); ok { // finished just now
			v.Upload, v.Err = st, st.Err
		} else {
			return
		}
	}
	if v.Upload.Archive != nil {
		var err error
		if v.Rows, v.Platform, err = s.importRows(r.Context(), v.Upload, nil); err != nil {
			v.Err = userError(err)
		}
	}
	s.renderImport(w, r, v)
}

// handleImageImportReading is polled by the page while an archive is read;
// the page is loaded again once that has ended.
func (s *Server) handleImageImportReading(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.imageLoader(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	st, ok := s.imports.load(id, sessionFrom(r).Username)
	if ok && st.Archive == nil && st.Err == "" && s.imports.complete(st) {
		if rd := s.readImport(st); rd != nil {
			s.renderPartial(w, "image_import_reading", imageImportView{Upload: st, Percent: int(rd.done.Load() * 100 / st.Size)})
			return
		}
	}
	if !ok {
		redirect(w, r, "/images/import")
		return
	}
	redirect(w, r, "/images/import/"+id)
}

func (s *Server) handleImageImportDiscard(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.imageLoader(w, r); !ok {
		return
	}
	if st, ok := s.imports.load(r.PathValue("id"), sessionFrom(r).Username); ok {
		s.imports.remove(st.ID)
		s.log.Info("image upload discarded", "file", st.FileName, "user", st.Owner)
	}
	redirect(w, r, "/images/import")
}

// runsOn reports whether an engine runs images of a platform natively. A
// Windows image also names the version of Windows it is for.
func runsOn(platform, engine string) bool {
	return platform == engine || strings.HasPrefix(platform, engine+":")
}

// importRows lists the images of an archive with the defaults (those the
// engine runs, under the names they have) or the posted form. It returns
// the engine's platform too.
func (s *Server) importRows(ctx context.Context, st *importUpload, form func(string) string) ([]importRow, string, error) {
	existing, err := s.localTags(ctx)
	if err != nil {
		return nil, "", err
	}
	engine := ""
	if info, err := s.rt.Info(ctx); err == nil {
		engine = imagearchive.CanonicalPlatform(info.Platform)
	}
	rows := make([]importRow, len(st.Archive.Images))
	for i, img := range st.Archive.Images {
		row := importRow{Index: i, Image: img, Selected: true, Native: engine == "", Tags: strings.Join(img.Tags, "\n")}
		row.variant = img.Variants[0]
		for _, v := range img.Variants {
			if v.Platform == "" || runsOn(v.Platform, engine) {
				row.Native, row.variant = true, v
				break
			}
		}
		row.Selected = row.Native
		if form != nil {
			idx := strconv.Itoa(i)
			row.Selected = form("sel_"+idx) == "on"
			row.Tags = strings.TrimSpace(strings.ReplaceAll(form("tags_"+idx), "\r", ""))
			v, ok := img.Variant(form("platform_" + idx))
			if ok {
				row.variant = v
			} else if row.Selected {
				row.Err = "Choose a platform."
			}
		}
		row.Platform = row.variant.Platform
		for _, f := range strings.FieldsFunc(row.Tags, func(c rune) bool { return c == ',' || unicode.IsSpace(c) }) {
			tag, err := imagearchive.NormalizeTag(f)
			if err == nil {
				err = runtime.ValidateImageRef(tag)
			}
			if err != nil {
				if row.Err == "" {
					row.Err = "Name: " + userError(err) + "."
				}
				continue
			}
			if slices.Contains(row.tags, tag) {
				continue
			}
			row.tags = append(row.tags, tag)
			id, ok := existing[tag]
			switch {
			case !ok:
			case id == row.variant.Config.Digest || row.variant.Manifest != nil && id == row.variant.Manifest.Digest:
				row.Same = append(row.Same, imagearchive.FamiliarTag(tag))
			default:
				row.Moves = append(row.Moves, imagearchive.FamiliarTag(tag))
			}
		}
		rows[i] = row
	}
	return rows, engine, nil
}

// localTags returns the ID of the image each local tag points to, by the
// full reference.
func (s *Server) localTags(ctx context.Context) (map[string]string, error) {
	imgs, err := s.rt.ListImages(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, img := range imgs {
		if img.Tag == "" || img.Tag == "<none>" {
			continue
		}
		if tag, err := imagearchive.NormalizeTag(img.Repository + ":" + img.Tag); err == nil {
			out[tag] = img.ID
		}
	}
	return out, nil
}

// checkImport checks the images chosen for import.
func checkImport(rows []importRow) error {
	selected, ok := false, true
	seen := map[string]bool{}
	for i := range rows {
		row := &rows[i]
		if !row.Selected {
			row.Err = ""
			continue
		}
		selected = true
		if row.Err == "" && len(row.tags) == 0 {
			row.Err = "Enter a name to import the image under."
		}
		for _, tag := range row.tags {
			if seen[tag] && row.Err == "" {
				row.Err = "Another image is imported as " + imagearchive.FamiliarTag(tag) + "."
			}
			seen[tag] = true
		}
		ok = ok && row.Err == ""
	}
	switch {
	case !selected:
		return fmt.Errorf("%w: select at least one image", runtime.ErrInvalid)
	case !ok:
		return fmt.Errorf("%w: correct the images marked below", runtime.ErrInvalid)
	}
	return nil
}

// handleImageImport starts importing the chosen images of an upload in the
// background.
func (s *Server) handleImageImport(w http.ResponseWriter, r *http.Request) {
	loader, ok := s.imageLoader(w, r)
	if !ok {
		return
	}
	st, ok := s.loadImport(w, r)
	if !ok {
		return
	}
	if st.Archive == nil {
		redirect(w, r, "/images/import/"+st.ID)
		return
	}
	rows, engine, err := s.importRows(r.Context(), st, r.PostFormValue)
	if err == nil {
		err = checkImport(rows)
	}
	if err != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.renderImport(w, r, imageImportView{Upload: st, Rows: rows, Platform: engine, Err: userError(err)})
		return
	}
	rows = slices.DeleteFunc(rows, func(row importRow) bool { return !row.Selected })
	u := s.imports
	u.mu.Lock()
	again := u.busy[st.ID]
	u.busy[st.ID] = true
	u.mu.Unlock()
	if again { // the form was sent twice
		redirect(w, r, "/images")
		return
	}
	s.log.Info("image import started", "file", st.FileName, "images", len(rows), "user", st.Owner)
	s.jobs.Start(importJobKind, st.FileName, st.Owner, func(ctx context.Context, progress func(string)) error {
		failed, err := s.importImages(ctx, loader, st, rows, progress)
		if !failed {
			u.remove(st.ID)
		} else {
			progress("The uploaded archive is kept for another try: Images → Import.")
		}
		u.mu.Lock()
		delete(u.busy, st.ID)
		u.mu.Unlock()
		return err
	})
	redirect(w, r, "/images")
}

// importImages loads the chosen images one after the other. One that fails
// does not stop the others.
func (s *Server) importImages(ctx context.Context, loader runtime.ImageLoader, st *importUpload, rows []importRow, progress func(string)) (failed bool, err error) {
	var bad, refs []string
	var last error
	for _, row := range rows {
		names := make([]string, len(row.tags))
		for i, tag := range row.tags {
			names[i] = imagearchive.FamiliarTag(tag)
		}
		label := strings.Join(names, ", ")
		what := volbackup.FormatBytes(row.Size())
		if row.Platform != "" {
			what = row.Platform + ", " + what
		}
		progress(fmt.Sprintf("Importing %s (%s)…", label, what))
		if err := s.loadImage(ctx, loader, st, row, progress); err != nil {
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			s.log.Warn("image import failed", "file", st.FileName, "image", label, "user", st.Owner, "error", err)
			last = errors.New(userError(err))
			progress(fmt.Sprintf("Importing %s failed: %v", label, last))
			bad = append(bad, label)
			continue
		}
		s.log.Info("image imported", "file", st.FileName, "image", label, "platform", row.Platform, "user", st.Owner)
		refs = append(refs, names...)
	}
	if s.updates != nil && len(refs) > 0 {
		// Not part of the job: without a network every registry runs into
		// its timeout.
		go s.updates.Refresh(context.WithoutCancel(ctx), refs...)
	}
	switch {
	case len(rows) == 1 && last != nil:
		return true, last
	case last != nil:
		return true, fmt.Errorf("%d of %d images failed: %s", len(bad), len(rows), strings.Join(bad, "; "))
	}
	progress("Imported " + plural(len(rows), "image") + ".")
	return false, nil
}

// loadImage streams one image of an upload into the engine.
func (s *Server) loadImage(ctx context.Context, loader runtime.ImageLoader, st *importUpload, row importRow, progress func(string)) error {
	pr, pw := io.Pipe()
	written := make(chan error, 1)
	go func() {
		err := imagearchive.Write(pw, s.imports.path(st.ID, "files"), row.variant, row.tags, s.caps().ImageLoadLayout)
		_ = pw.CloseWithError(err)
		written <- err
	}()
	err := loader.LoadImage(ctx, pr, progress)
	_ = pr.Close()
	if werr := <-written; err != nil && werr != nil && !errors.Is(werr, io.ErrClosedPipe) {
		return werr // the cause: a file of the upload could not be read
	}
	return err
}
