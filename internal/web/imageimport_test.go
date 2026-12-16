package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	at "github.com/svenbeisiegel/containerui/internal/imagearchive/archivetest"
	"github.com/svenbeisiegel/containerui/internal/jobs"
	"github.com/svenbeisiegel/containerui/internal/runtime"
	"github.com/svenbeisiegel/containerui/internal/runtime/fake"
)

// startImport starts an upload and returns its id.
func (e *env) startImport(name string, size int) string {
	e.t.Helper()
	w := e.post("/images/import/upload", url.Values{"name": {name}, "size": {fmt.Sprint(size)}})
	var res struct {
		Next  string
		Chunk int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); w.Code != http.StatusCreated || err != nil || res.Chunk != importChunk {
		e.t.Fatalf("start = %d %s", w.Code, w.Body.String())
	}
	return strings.TrimPrefix(res.Next, "/images/import/")
}

func (e *env) chunk(id string, data []byte, start, end int) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doRaw("PUT", "/images/import/upload/"+id, bytes.NewReader(data[start:end]), func(r *http.Request) {
		r.Header.Set("X-CSRF-Token", e.csrf)
		r.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(data)))
	})
}

// uploadImage uploads an archive in one chunk and waits until it is read.
func (e *env) uploadImage(name string, data []byte) string {
	e.t.Helper()
	id := e.startImport(name, len(data))
	if w := e.chunk(id, data, 0, len(data)); w.Code != http.StatusNoContent {
		e.t.Fatalf("chunk = %d %s", w.Code, w.Body.String())
	}
	e.waitRead(id)
	return id
}

func (e *env) waitRead(id string) {
	e.t.Helper()
	for range 500 {
		if st, ok := e.srv.imports.describe(id); ok && (st.Archive != nil || st.Err != "") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("the archive was not read")
}

func (e *env) importJob() jobs.Job {
	e.t.Helper()
	for range 500 {
		if l := e.jobs.List(importJobKind); len(l) > 0 && l[0].Done() {
			return l[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("no import finished")
	return jobs.Job{}
}

func (e *env) hasImage(ref string) bool {
	imgs, err := e.rt.ListImages(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, i := range imgs {
		if i.Ref() == ref {
			return true
		}
	}
	return false
}

func TestImageImport(t *testing.T) {
	e := newEnv(t)
	e.login()
	if body := e.do("GET", "/images", nil).Body.String(); !strings.Contains(body, `href="/images/import"`) {
		t.Error("no import button")
	}
	id := e.uploadImage("images.tar", at.DockerSave())
	w := e.do("GET", "/images/import/"+id, nil)
	body := w.Body.String()
	for _, want := range []string{
		`name="sel_0" checked`, `name="sel_1"  aria`, // the fake engine runs linux/amd64
		"registry.example.com:5000/team/foo:2", "not linux/amd64", "alpine:latest will point to the imported image",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review page lacks %q", want)
		}
	}
	// The unpacked archive is kept, the file itself is not.
	if _, err := os.Stat(e.srv.imports.path(id, "archive")); !os.IsNotExist(err) {
		t.Errorf("the uploaded file is kept: %v", err)
	}

	form := url.Values{"sel_0": {"on"}, "platform_0": {"linux/amd64"}, "tags_0": {"alpine:offline\r\nghcr.io/me/alpine"},
		"platform_1": {"linux/arm64"}, "tags_1": {"not looked at!"}}
	if w := e.post("/images/import/"+id, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/images" {
		t.Fatalf("import = %d %s", w.Code, w.Body.String())
	}
	j := e.importJob()
	if j.Status != jobs.Succeeded || j.Target != "images.tar" || j.Lines[len(j.Lines)-1] != "Imported 1 image." {
		t.Errorf("job = %+v", j)
	}
	if !e.hasImage("alpine:offline") || !e.hasImage("ghcr.io/me/alpine:latest") || e.hasImage("localhost/foo:1") {
		t.Errorf("wrong images; calls %v", e.callsWith("load"))
	}
	if _, err := os.Stat(e.srv.imports.path(id)); !os.IsNotExist(err) {
		t.Errorf("the upload is kept after the import: %v", err)
	}
	if w := e.do("GET", "/images/import/"+id, nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "is gone") {
		t.Errorf("imported upload = %d", w.Code)
	}
}

func TestImageImportPlatforms(t *testing.T) {
	e := newEnv(t)
	e.login()
	arm, amd := at.OCIImage("linux/arm64", "arm"), at.OCIImage("linux/amd64", "amd")
	index := at.Index(arm.Desc, amd.Desc)
	id := e.uploadImage("multi.tar", at.Tar(at.Layout([]at.Desc{at.Describe(at.IndexType, index).Named(at.RefName, "v1")},
		map[string][]byte{at.BlobName(index): index}, arm.Blobs, amd.Blobs)...))
	body := e.do("GET", "/images/import/"+id, nil).Body.String()
	if !strings.Contains(body, `<option value="linux/amd64" selected>`) || !strings.Contains(body, ">multi:v1</textarea>") {
		t.Errorf("review page:\n%s", body)
	}
	if w := e.post("/images/import/"+id, url.Values{"sel_0": {"on"}, "platform_0": {"linux/s390x"}, "tags_0": {"multi:v1"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown platform = %d", w.Code)
	}
	e.post("/images/import/"+id, url.Values{"sel_0": {"on"}, "platform_0": {"linux/arm64"}, "tags_0": {"multi:v1"}})
	if j := e.importJob(); j.Status != jobs.Succeeded {
		t.Errorf("job = %+v", j)
	}
	if got := strings.Join(e.callsWith("load"), "; "); got != "load multi:v1 linux/arm64" {
		t.Errorf("calls = %q", got)
	}
}

func TestImageImportChecksTheForm(t *testing.T) {
	e := newEnv(t)
	e.login()
	id := e.uploadImage("images.tar", at.DockerSave())
	base := func(tags0, tags1 string) url.Values {
		return url.Values{"sel_0": {"on"}, "sel_1": {"on"}, "platform_0": {"linux/amd64"}, "platform_1": {"linux/arm64"}, "tags_0": {tags0}, "tags_1": {tags1}}
	}
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{url.Values{}, "select at least one image"},
		{base("", "a:1"), "Enter a name"},
		{base("Bad Name!", "a:1"), "is not an image name"},
		{base("a:1", "docker.io/library/a:1"), "Another image is imported as a:1"},
		{base("--input", "b:1"), "is not an image name"},
	} {
		w := e.post("/images/import/"+id, c.form)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%v = %d, want %q", c.form, w.Code, c.want)
		}
	}
	if calls := e.callsWith("load"); len(calls) != 0 {
		t.Errorf("loaded %v", calls)
	}
}

// One image that fails does not stop the others, and the upload stays.
func TestImageImportFailure(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.rt.LoadErr = func(tag string) error {
		if tag == "one:1" {
			return &runtime.CommandError{Op: "image load", Output: "no space left on device"}
		}
		return nil
	}
	id := e.uploadImage("images.tar", at.DockerSave())
	form := url.Values{"sel_0": {"on"}, "sel_1": {"on"}, "platform_0": {"linux/amd64"}, "platform_1": {"linux/arm64"}, "tags_0": {"one:1"}, "tags_1": {"two:2"}}
	e.post("/images/import/"+id, form)
	j := e.importJob()
	if j.Status != jobs.Failed || j.Error != "1 of 2 images failed: one:1" || !strings.Contains(strings.Join(j.Lines, "\n"), "no space left on device") {
		t.Errorf("job = %+v", j)
	}
	if !e.hasImage("two:2") {
		t.Error("the second image was not imported")
	}
	if body := e.do("GET", "/images/import", nil).Body.String(); !strings.Contains(body, `href="/images/import/`+id+`"`) {
		t.Error("the upload is not offered again")
	}
}

func TestImageUploadChunks(t *testing.T) {
	e := newEnv(t)
	e.login()
	data := at.DockerSave()
	id := e.startImport("images.tar", len(data))
	a, b := len(data)/3, 2*len(data)/3

	// A chunk ahead of its turn is told where to go on.
	if w := e.chunk(id, data, a, b); w.Code != http.StatusRequestedRangeNotSatisfiable || w.Header().Get("Content-Range") != "bytes */0" {
		t.Errorf("early chunk = %d %q", w.Code, w.Header().Get("Content-Range"))
	}
	if w := e.chunk(id, data, 0, a); w.Code != http.StatusNoContent {
		t.Errorf("first chunk = %d", w.Code)
	}
	// Its answer was lost: sent again, it is not added twice.
	if w := e.chunk(id, data, 0, a); w.Code != http.StatusNoContent || e.srv.imports.received(id) != int64(a) {
		t.Errorf("repeated chunk = %d, %d bytes", w.Code, e.srv.imports.received(id))
	}
	// One that breaks off is undone.
	w := e.doRaw("PUT", "/images/import/upload/"+id, bytes.NewReader(data[a:a+10]), func(r *http.Request) {
		r.Header.Set("X-CSRF-Token", e.csrf)
		r.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b-1, len(data)))
	})
	if w.Code != http.StatusInternalServerError || e.srv.imports.received(id) != int64(a) {
		t.Errorf("broken chunk = %d, %d bytes", w.Code, e.srv.imports.received(id))
	}
	// An upload that is not complete cannot be opened.
	if w := e.do("GET", "/images/import/"+id, nil); w.Code != http.StatusConflict {
		t.Errorf("incomplete upload = %d", w.Code)
	}
	for _, c := range [][2]int{{a, b}, {b, len(data)}, {b, len(data)}} {
		if w := e.chunk(id, data, c[0], c[1]); w.Code != http.StatusNoContent {
			t.Errorf("chunk %v = %d", c, w.Code)
		}
	}
	e.waitRead(id)
	if st, _ := e.srv.imports.describe(id); st.Archive == nil || len(st.Archive.Images) != 2 {
		t.Errorf("read %+v", st)
	}
	// The poll of the page ends with its reload.
	if w := e.do("GET", "/partials/images/import/"+id, nil, htmx); w.Header().Get("HX-Redirect") != "/images/import/"+id {
		t.Errorf("poll = %d %v", w.Code, w.Header())
	}
}

func TestImageUploadRefusals(t *testing.T) {
	e := newEnv(t)
	e.login()
	for _, form := range []url.Values{{"name": {""}, "size": {"5"}}, {"name": {"a.tar"}, "size": {"0"}}, {"name": {"a.tar"}, "size": {"x"}}} {
		if w := e.post("/images/import/upload", form); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v = %d", form, w.Code)
		}
	}
	data := []byte("not an image at all")
	id := e.startImport("x.tar", len(data))
	for cr, want := range map[string]int{"": 400, "bytes 0-4/5": 400, "bytes 5-4/19": 400, "bytes 0-19/19": 400} {
		w := e.doRaw("PUT", "/images/import/upload/"+id, bytes.NewReader(data), func(r *http.Request) {
			r.Header.Set("X-CSRF-Token", e.csrf)
			r.Header.Set("Content-Range", cr)
		})
		if w.Code != want {
			t.Errorf("Content-Range %q = %d", cr, w.Code)
		}
	}
	if w := e.doRaw("PUT", "/images/import/upload/"+id, bytes.NewReader(data)); w.Code != http.StatusForbidden {
		t.Errorf("no csrf = %d", w.Code)
	}
	big := e.startImport("big.tar", importChunk*2)
	if w := e.chunk(big, make([]byte, importChunk*2), 0, importChunk+1); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large chunk = %d", w.Code)
	}

	// What is no image says so, and can be discarded.
	e.chunk(id, data, 0, len(data))
	e.waitRead(id)
	if body := e.do("GET", "/images/import/"+id, nil).Body.String(); !strings.Contains(body, "This is not a tar archive") || strings.Contains(body, "image-import-form") {
		t.Errorf("refused archive:\n%s", body)
	}
	if w := e.post("/images/import/"+id+"/discard", nil); w.Code != http.StatusSeeOther {
		t.Errorf("discard = %d", w.Code)
	}
	if _, err := os.Stat(e.srv.imports.path(id)); !os.IsNotExist(err) {
		t.Errorf("discard kept it: %v", err)
	}
}

func TestImageUploadOwnerAndAge(t *testing.T) {
	e := newEnv(t)
	e.login()
	data := at.DockerSave()
	st, err := e.srv.imports.create("theirs.tar", "someone-else", int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if w := e.chunk(st.ID, data, 0, len(data)); w.Code != http.StatusNotFound {
		t.Errorf("chunk of another user's upload = %d", w.Code)
	}
	if w := e.do("GET", "/images/import/"+st.ID, nil); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "theirs.tar") {
		t.Errorf("another user's upload = %d", w.Code)
	}
	e.post("/images/import/"+st.ID+"/discard", nil)
	if _, ok := e.srv.imports.describe(st.ID); !ok {
		t.Error("another user's upload was discarded")
	}
	e.srv.imports.sweep(time.Now().Add(23 * time.Hour))
	if _, ok := e.srv.imports.describe(st.ID); !ok {
		t.Error("swept too early")
	}
	e.srv.imports.sweep(time.Now().Add(25 * time.Hour))
	if _, err := os.Stat(e.srv.imports.path(st.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old upload kept: %v", err)
	}
}

// After a restart while the archive was read, opening the page reads it.
func TestImageImportReadsAfterRestart(t *testing.T) {
	e := newEnv(t)
	e.login()
	data := at.DockerSave()
	id := e.startImport("images.tar", len(data))
	if err := e.srv.imports.add(id, 0, int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(e.srv.imports.path(id, "files"), 0o700)
	_ = os.WriteFile(e.srv.imports.path(id, "files", "1"), []byte("half"), 0o600)
	if w := e.do("GET", "/images/import/"+id, nil); w.Code != http.StatusOK {
		t.Errorf("page = %d", w.Code)
	}
	e.waitRead(id)
	if st, _ := e.srv.imports.describe(id); st.Archive == nil {
		t.Errorf("read %+v", st)
	}
}

func TestImageImportHidden(t *testing.T) {
	for name, opt := range map[string]func(*Options){
		"no folder": func(o *Options) { o.ImageUploadDir = "" },
		"runtime":   func(o *Options) { o.Runtime.(*fake.Runtime).NoImageLoad = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnvWith(t, opt)
			e.login()
			if strings.Contains(e.do("GET", "/images", nil).Body.String(), "/images/import") {
				t.Error("import button shown")
			}
			if w := e.do("GET", "/images/import", nil); w.Code != http.StatusNotFound {
				t.Errorf("page = %d", w.Code)
			}
			if w := e.post("/images/import/upload", url.Values{"name": {"a.tar"}, "size": {"5"}}); w.Code != http.StatusNotFound {
				t.Errorf("start = %d", w.Code)
			}
		})
	}
}
