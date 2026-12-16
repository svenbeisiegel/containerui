package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/svenbeisiegel/containerui/internal/runtime"
)

var _ runtime.ImageLoader = (*Driver)(nil)

func (d *Driver) LoadImage(ctx context.Context, r io.Reader, progress func(string)) error {
	if !d.flavor.imageLoad {
		return fmt.Errorf("image load: %w", runtime.ErrUnsupported)
	}
	ctx, cancel := context.WithTimeout(ctx, d.pullTimeout)
	defer cancel()
	args := []string{"image", "load"}
	if d.flavor.imageLoadFile {
		f, err := os.CreateTemp("", "containerui-image-*.tar")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = io.Copy(f, r)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		args, r = append(args, "--input", f.Name()), nil
	}
	var out bytes.Buffer
	if err := d.exchange(ctx, "image load", args, r, &out); err != nil {
		return err
	}
	if progress != nil {
		for _, line := range strings.Split(string(normalize(out.Bytes())), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				progress(line)
			}
		}
	}
	return nil
}
