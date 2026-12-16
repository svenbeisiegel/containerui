package dockerapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/svenbeisiegel/containerui/internal/runtime"
	"github.com/svenbeisiegel/containerui/internal/runtime/cli"
)

func TestLoadImage(t *testing.T) {
	var body, contentType string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /images/load", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, contentType = string(b), r.Header.Get("Content-Type")
		_, _ = io.WriteString(w, `{"status":"Loading layer","progressDetail":{"current":1,"total":2},"progress":"[=>  ]","id":"abc"}`+"\n"+
			`{"stream":"Loaded image: app:1\n"}`+"\n")
	})
	d, r := newDriver(t, cli.Docker, mux, Options{})
	var lines []string
	if err := d.LoadImage(context.Background(), strings.NewReader("a tar"), func(l string) { lines = append(lines, l) }); err != nil {
		t.Fatal(err)
	}
	if body != "a tar" || contentType != "application/x-tar" {
		t.Errorf("daemon got %q (%s)", body, contentType)
	}
	if want := []string{"Loaded image: app:1"}; !reflect.DeepEqual(lines, want) {
		t.Errorf("progress %q", lines)
	}
	if calls := r.called(); len(calls) != 0 {
		t.Errorf("CLI called: %v", calls)
	}
}

// The daemon answers 200 first, so a failure arrives inside the stream.
func TestLoadImageErrorInStream(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /images/load", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"errorDetail":{"message":"invalid diffID for layer 0"},"error":"invalid diffID for layer 0"}`+"\n")
	})
	d, r := newDriver(t, cli.Docker, mux, Options{})
	err := d.LoadImage(context.Background(), strings.NewReader("a tar"), nil)
	var ce *runtime.CommandError
	if !errors.As(err, &ce) || ce.Output != "invalid diffID for layer 0" {
		t.Errorf("load error: %v", err)
	}
	if calls := r.called(); len(calls) != 0 {
		t.Errorf("CLI called: %v", calls)
	}
}

// closeSpy fails the test when the archive is closed or read: the CLI still
// needs all of it.
type closeSpy struct {
	io.Reader
	used bool
}

func (c *closeSpy) Read(p []byte) (int, error) { c.used = true; return c.Reader.Read(p) }
func (c *closeSpy) Close() error               { c.used = true; return nil }

func TestLoadImageFallback(t *testing.T) {
	// The connection breaks: part of the archive is gone, so no retry.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /images/load", func(w http.ResponseWriter, r *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	})
	d, r := newDriver(t, cli.Docker, mux, Options{})
	if err := d.LoadImage(context.Background(), strings.NewReader("a tar"), nil); err == nil {
		t.Error("broken load succeeded")
	}
	if calls := r.called(); len(calls) != 0 {
		t.Errorf("CLI called: %v", calls)
	}

	// The socket cannot be reached: the CLI loads the untouched archive.
	d, r = newDriver(t, cli.Docker, nil, Options{})
	spy := &closeSpy{Reader: strings.NewReader("a tar")}
	if err := d.LoadImage(context.Background(), spy, nil); err != nil {
		t.Fatal(err)
	}
	if calls := r.called(); len(calls) != 1 || calls[0] != "image load" {
		t.Errorf("CLI calls %v", calls)
	}
	if spy.used {
		t.Error("the archive was read or closed before the CLI got it")
	}
}
