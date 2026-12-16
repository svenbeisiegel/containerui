//go:build integration

package dockerapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/svenbeisiegel/containerui/internal/config"
	"github.com/svenbeisiegel/containerui/internal/imagearchive"
	"github.com/svenbeisiegel/containerui/internal/runtime"
	"github.com/svenbeisiegel/containerui/internal/runtime/cli"
)

// TestLoadArchives imports every image archive in the folder
// CONTAINERUI_IT_ARCHIVES the way the import page does, through the Engine
// API and the CLI, and runs a container from each image (they need a "true"
// command). It only creates images and containers named cui-it-load:
//
//	docker save busybox:stable -o /tmp/archives/busybox.tar
//	CONTAINERUI_IT_ARCHIVES=/tmp/archives go test -tags integration -run LoadArchives ./internal/runtime/dockerapi/
func TestLoadArchives(t *testing.T) {
	folder := os.Getenv("CONTAINERUI_IT_ARCHIVES")
	if folder == "" {
		t.Skip("CONTAINERUI_IT_ARCHIVES names no folder with image archives")
	}
	files, err := filepath.Glob(filepath.Join(folder, "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no archives in %s (%v)", folder, err)
	}
	for _, f := range []*cli.Flavor{cli.Docker, cli.Podman} {
		t.Run(f.Name, func(t *testing.T) {
			c, err := cli.New(f, config.Runtime{})
			if err != nil {
				t.Skip(err)
			}
			info, err := c.Info(context.Background())
			if err != nil {
				t.Skip("daemon not answering: ", err)
			}
			t.Logf("%s %s, platform %s, layout %v", f.Name, info.Version, info.Platform, c.Capabilities().ImageLoadLayout)
			drivers := map[string]runtime.Runtime{"cli": c}
			if sock := c.APISocket(context.Background()); sock != "" {
				a := Wrap(c, sock, Options{})
				ai, err := a.Info(context.Background())
				if err != nil || ai.Platform != info.Platform {
					t.Errorf("platform: API %q (%v), CLI %q", ai.Platform, err, info.Platform)
				}
				drivers["api"] = a
			}
			for via, d := range drivers {
				for _, file := range files {
					t.Run(via+"/"+filepath.Base(file), func(t *testing.T) { loadArchive(t, d, info.Platform, file) })
				}
			}
		})
	}
}

func loadArchive(t *testing.T, d runtime.Runtime, host, file string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dir := t.TempDir()
	archive, err := imagearchive.Read(ctx, f, dir, filepath.Base(file))
	if err != nil {
		t.Fatal(err)
	}
	for i, img := range archive.Images {
		v, ok := img.Variant(host)
		if !ok {
			t.Errorf("image %d %v has no %s", i, img.Names, host)
			continue
		}
		ref := fmt.Sprintf("cui-it-load:%d-%d", time.Now().UnixNano(), i)
		tag, err := imagearchive.NormalizeTag(ref)
		if err != nil {
			t.Fatal(err)
		}
		pr, pw := io.Pipe()
		go func() {
			pw.CloseWithError(imagearchive.Write(pw, dir, v, []string{tag}, d.Capabilities().ImageLoadLayout))
		}()
		var lines []string
		err = d.(runtime.ImageLoader).LoadImage(ctx, pr, func(l string) { lines = append(lines, l) })
		_ = pr.Close()
		if err != nil {
			t.Errorf("load image %d %v: %v", i, img.Names, err)
			continue
		}
		t.Cleanup(func() { _ = d.RemoveImage(context.Background(), ref, true) })

		raw, err := d.InspectImage(ctx, ref)
		if err != nil {
			t.Errorf("inspect %s: %v (%q)", ref, err, lines)
			continue
		}
		type doc struct {
			ID           string `json:"Id"`
			Os           string
			Architecture string
			RepoDigests  []string
		}
		var one doc
		if json.Unmarshal(raw, &one) != nil || one.ID == "" {
			var list []doc
			if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
				t.Fatalf("inspect document: %v", err)
			}
			one = list[0]
		}
		if got := one.Os + "/" + one.Architecture; !strings.HasPrefix(host, got) {
			t.Errorf("%s is for %s, want %s", ref, got, host)
		}
		name := strings.ReplaceAll(ref, ":", "-")
		if _, err := d.CreateContainer(ctx, runtime.CreateContainerOpts{Image: ref, Name: name, Cmd: []string{"true"}, Start: true}); err != nil {
			t.Errorf("run %s: %v", ref, err)
		}
		_ = d.RemoveContainer(ctx, name, true)
		manifest := ""
		if v.Manifest != nil {
			manifest = v.Manifest.Digest
		}
		t.Logf("%v %s: %q, id %s, config %s, manifest %s, digests %v", img.Names, v.Platform, lines, one.ID, v.Config.Digest, manifest, one.RepoDigests)
	}
}
