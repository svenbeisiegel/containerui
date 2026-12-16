package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/svenbeisiegel/containerui/internal/config"
	"github.com/svenbeisiegel/containerui/internal/runtime"
)

func TestLoadImage(t *testing.T) {
	for _, f := range []*Flavor{Docker, Podman} {
		r := &fakeRunner{exchangeOut: "Loaded image: app:1\r\n\r\nLoaded image: app:2\n"}
		d := NewWithRunner(r, f, config.Runtime{})
		var lines []string
		if err := d.LoadImage(context.Background(), strings.NewReader("a tar"), func(l string) { lines = append(lines, l) }); err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		if want := [][]string{{"image", "load"}}; !reflect.DeepEqual(r.calls, want) {
			t.Errorf("%s: calls %v", f.Name, r.calls)
		}
		if string(r.exchangeIn) != "a tar" {
			t.Errorf("%s: stdin %q", f.Name, r.exchangeIn)
		}
		if want := []string{"Loaded image: app:1", "Loaded image: app:2"}; !reflect.DeepEqual(lines, want) {
			t.Errorf("%s: progress %q", f.Name, lines)
		}
	}
}

func TestLoadImageError(t *testing.T) {
	r := &fakeRunner{stderr: "unexpected EOF\n", code: 1}
	err := NewWithRunner(r, Docker, config.Runtime{}).LoadImage(context.Background(), strings.NewReader("x"), nil)
	var ce *runtime.CommandError
	if !errors.As(err, &ce) || ce.Output != "unexpected EOF" || ce.Op != "image load" {
		t.Errorf("load error: %v", err)
	}
}

// fileRunner reads the file passed with --input while the command runs.
type fileRunner struct {
	fakeRunner
	content string
}

func (f *fileRunner) Exchange(ctx context.Context, args []string, stdin io.Reader, w io.Writer) ([]byte, int, error) {
	b, err := os.ReadFile(args[len(args)-1])
	if err != nil {
		return nil, 0, err
	}
	f.content = string(b)
	return f.fakeRunner.Exchange(ctx, args, stdin, w)
}

func TestLoadImageFromFile(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	r := &fileRunner{}
	if err := NewWithRunner(r, WSLC, config.Runtime{}).LoadImage(context.Background(), strings.NewReader("a tar"), nil); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || len(r.calls[0]) != 4 || strings.Join(r.calls[0][:3], " ") != "image load --input" {
		t.Fatalf("calls %v", r.calls)
	}
	if r.content != "a tar" || len(r.exchangeIn) != 0 {
		t.Errorf("file %q, stdin %q", r.content, r.exchangeIn)
	}
	if _, err := os.Stat(r.calls[0][3]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary file was kept: %v", err)
	}
}
