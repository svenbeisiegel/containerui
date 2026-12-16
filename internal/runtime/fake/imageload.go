package fake

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/svenbeisiegel/containerui/internal/imagearchive"
	"github.com/svenbeisiegel/containerui/internal/runtime"
)

var _ runtime.ImageLoader = (*Runtime)(nil)

// LoadImage reads the archive like an engine and adds its images.
func (f *Runtime) LoadImage(ctx context.Context, r io.Reader, progress func(string)) error {
	dir, err := os.MkdirTemp("", "containerui-fake-load")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	a, err := imagearchive.Read(ctx, r, dir, "image.tar")
	if err != nil {
		return err
	}
	for _, img := range a.Images {
		v := img.Variants[0]
		for _, tag := range img.Tags {
			f.mu.Lock()
			err := f.record("load %s %s", tag, v.Platform)
			if err == nil && f.LoadErr != nil {
				err = f.LoadErr(tag)
			}
			f.mu.Unlock()
			if err != nil {
				return err
			}
			repo, t := runtime.SplitRef(tag)
			f.AddImage(runtime.Image{ID: v.Config.Digest, Repository: repo, Tag: t, Size: fmt.Sprintf("%dB", v.Size()), Created: time.Now()})
			if progress != nil {
				progress("Loaded image: " + tag)
			}
		}
	}
	return nil
}
