package imagearchive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"

	at "github.com/svenbeisiegel/containerui/internal/imagearchive/archivetest"
)

func mustRead(t *testing.T, data []byte, name string) (*Archive, string) {
	t.Helper()
	dir := t.TempDir()
	a, err := Read(context.Background(), bytes.NewReader(data), dir, name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return a, dir
}

func refused(t *testing.T, data []byte, want string) {
	t.Helper()
	dir := t.TempDir()
	_, err := Read(context.Background(), bytes.NewReader(data), dir, "image.tar")
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want ErrInvalid saying %q", err, want)
	}
	if entries, _ := os.ReadDir(dir); len(entries) > 0 {
		t.Errorf("a refused archive left %d files", len(entries))
	}
}

func packed(t *testing.T, data []byte, open func(io.Writer) (io.WriteCloser, error)) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := open(&out)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(data)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func gz(t *testing.T, data []byte) []byte {
	return packed(t, data, func(w io.Writer) (io.WriteCloser, error) { return gzip.NewWriter(w), nil })
}

func zst(t *testing.T, data []byte) []byte {
	return packed(t, data, func(w io.Writer) (io.WriteCloser, error) { return zstd.NewWriter(w) })
}

func TestDockerSave(t *testing.T) {
	a, dir := mustRead(t, at.DockerSave(), "images.tar")
	if a.Format != FormatDocker || len(a.Images) != 2 {
		t.Fatalf("format %s, %d images", a.Format, len(a.Images))
	}
	one, two := a.Images[0], a.Images[1]
	if !reflect.DeepEqual(one.Tags, []string{"alpine:latest"}) || one.Variants[0].Platform != "linux/amd64" {
		t.Errorf("first image = %+v", one)
	}
	if !reflect.DeepEqual(two.Tags, []string{"localhost/foo:1", "registry.example.com:5000/team/foo:2"}) || two.Variants[0].Platform != "linux/arm64" {
		t.Errorf("second image = %+v", two)
	}
	if l := two.Variants[0].Layers; len(l) != 2 || l[0].Digest != at.Digest(at.Layer("a")) || l[1].Digest != at.Digest(at.Layer("b")) {
		t.Errorf("layers = %+v", l)
	}

	// Writing one image gives an archive with that image alone.
	for _, layout := range []bool{false, true} {
		var out bytes.Buffer
		if err := Write(&out, dir, two.Variants[0], []string{"docker.io/library/bar:3"}, layout); err != nil {
			t.Fatal(err)
		}
		b, _ := mustRead(t, out.Bytes(), "x.tar")
		if b.Format != FormatDocker || len(b.Images) != 1 || !reflect.DeepEqual(b.Images[0].Tags, []string{"bar:3"}) {
			t.Fatalf("layout %v: wrote %+v", layout, b)
		}
		if got, want := digests(b.Images[0].Variants[0]), digests(two.Variants[0]); got != want {
			t.Errorf("layout %v: content %s, want %s", layout, got, want)
		}
	}
}

func digests(v Variant) string {
	s := v.Config.Digest
	for _, l := range v.Layers {
		s += " " + l.Digest
	}
	return s
}

// docker save 25 writes a layout and manifest.json, and lists an image once
// for each tag.
func TestDockerSave25(t *testing.T) {
	img := at.OCIImage("linux/amd64", "25")
	entries := append(at.Layout([]at.Desc{
		img.Desc.Named(at.ContainerdName, "docker.io/library/app:1", at.RefName, "1"),
		img.Desc.Named(at.ContainerdName, "docker.io/library/app:2", at.RefName, "2"),
	}, img.Blobs), at.File("manifest.json", []byte(`[{"Config":"nonsense","Layers":["nonsense"]}]`)))
	a, dir := mustRead(t, at.Tar(entries...), "app.tar")
	if a.Format != FormatOCI || len(a.Images) != 1 || !reflect.DeepEqual(a.Images[0].Tags, []string{"app:1", "app:2"}) {
		t.Fatalf("archive = %+v", a)
	}
	v := a.Images[0].Variants[0]
	if v.Manifest == nil || v.Manifest.Digest != at.Digest(img.Manifest) {
		t.Errorf("manifest = %+v", v.Manifest)
	}

	// With the layout, docker's containerd store finds the same manifest,
	// and its classic store finds manifest.json.
	var out bytes.Buffer
	if err := Write(&out, dir, v, []string{"docker.io/library/app:1", "ghcr.io/me/app:9"}, true); err != nil {
		t.Fatal(err)
	}
	files := untar(t, out.Bytes())
	var docker []dockerEntry
	if err := json.Unmarshal(files["manifest.json"], &docker); err != nil || len(docker) != 1 ||
		files[docker[0].Config] == nil || files[docker[0].Layers[0]] == nil || len(docker[0].RepoTags) != 2 {
		t.Errorf("manifest.json = %s", files["manifest.json"])
	}
	b, _ := mustRead(t, out.Bytes(), "x.tar")
	if b.Format != FormatOCI || b.Images[0].Variants[0].Manifest.Digest != v.Manifest.Digest || !reflect.DeepEqual(b.Images[0].Tags, []string{"app:1", "ghcr.io/me/app:9"}) {
		t.Errorf("wrote %+v", b)
	}

	// Without it, only docker save's form is left.
	out.Reset()
	if err := Write(&out, dir, v, []string{"docker.io/library/app:1"}, false); err != nil {
		t.Fatal(err)
	}
	files = untar(t, out.Bytes())
	if files["index.json"] != nil || files["oci-layout"] != nil || files[blobName(v.Manifest.Digest)] != nil || len(files) != 3 {
		t.Errorf("docker form has %d files", len(files))
	}
}

func untar(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if out[h.Name] != nil {
			t.Errorf("%s is there twice", h.Name)
		}
		out[h.Name], _ = io.ReadAll(tr)
	}
}

// containerd exports the index an image was pulled with whole, with only
// the platforms it was asked for.
func TestIndex(t *testing.T) {
	amd, arm := at.OCIImage("linux/amd64", "amd"), at.OCIImage("linux/arm64", "arm")
	att := at.OCIImage("unknown/unknown", "att")
	index := at.Index(amd.Desc, arm.Desc, att.Desc.Named(annotationRefType, "attestation-manifest"))
	desc := at.Describe(at.IndexType, index).Named(at.ContainerdName, "quay.io/org/multi:1")
	blobs := map[string][]byte{at.BlobName(index): index}

	a, _ := mustRead(t, at.Tar(at.Layout([]at.Desc{desc}, blobs, amd.Blobs, arm.Blobs, att.Blobs)...), "m.tar")
	img := a.Images[0]
	if len(img.Variants) != 2 || img.Incomplete != 0 || img.Tags[0] != "quay.io/org/multi:1" {
		t.Errorf("whole index = %+v", img)
	}
	if v, ok := img.Variant("linux/arm64"); !ok || v.Manifest.Digest != at.Digest(arm.Manifest) {
		t.Errorf("arm64 = %+v", v)
	}

	a, _ = mustRead(t, at.Tar(at.Layout([]at.Desc{desc}, blobs, amd.Blobs)...), "m.tar")
	if img := a.Images[0]; len(img.Variants) != 1 || img.Incomplete != 1 {
		t.Errorf("sparse index = %+v", img)
	}

	refused(t, at.Tar(at.Layout([]at.Desc{desc}, blobs)...), "none of the platforms")
}

// Signatures and the like are counted, not offered.
func TestArtifacts(t *testing.T) {
	img := at.OCIImage("linux/amd64", "signed")
	sig := at.ImageOf("", []byte(`{}`), at.ConfigType, "application/vnd.dev.cosign.simplesigning.v1+json", []byte("sig"))
	a, _ := mustRead(t, at.Tar(at.Layout([]at.Desc{img.Desc, sig.Desc}, img.Blobs, sig.Blobs)...), "s.tar")
	if len(a.Images) != 1 || a.Skipped != 1 {
		t.Errorf("archive = %+v", a)
	}
	refused(t, at.Tar(at.Layout([]at.Desc{sig.Desc}, sig.Blobs)...), "only signatures")
}

func TestTagSuggestions(t *testing.T) {
	a, b := at.OCIImage("linux/amd64", "a"), at.OCIImage("linux/amd64", "b")
	c := at.OCIImage("linux/amd64", "c")
	got, _ := mustRead(t, at.Tar(at.Layout([]at.Desc{
		a.Desc.Named(at.RefName, "v3"), b.Desc, c.Desc.Named(at.ContainerdName, "docker.io/library/x@"+at.Digest(c.Manifest)),
	}, a.Blobs, b.Blobs, c.Blobs)...), `C:\My Service.tar.gz`)
	var tags []string
	for _, img := range got.Images {
		tags = append(tags, strings.Join(img.Tags, ","))
	}
	if s := strings.Join(tags, " "); s != "my-service:v3 my-service:latest my-service-2:latest" {
		t.Errorf("tags = %s", s)
	}
	for file, want := range map[string]string{"alpine.tar": "alpine", "a_b.1.tar.zst": "a-b-1", "ÄÖ.tar": "image", "x.tgz": "x", "noext": "noext"} {
		if got := fileRepository(file); got != want {
			t.Errorf("fileRepository(%q) = %q, want %q", file, got, want)
		}
	}
}

func TestNormalizeTag(t *testing.T) {
	for in, want := range map[string]string{
		"alpine": "docker.io/library/alpine:latest", " me/app:1 ": "docker.io/me/app:1",
		"localhost/foo:1": "localhost/foo:1", "reg.example.com:5000/a/b": "reg.example.com:5000/a/b:latest",
		"Foo:1": "", "a b:1": "", "": "", "x:": "", "alpine@sha256:" + strings.Repeat("a", 64): "", "--flag": "",
	} {
		got, err := NormalizeTag(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("NormalizeTag(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if got := FamiliarTag("docker.io/library/alpine:1"); got != "alpine:1" {
		t.Error(got)
	}
}

func TestCompression(t *testing.T) {
	img := at.OCIImage("linux/amd64", "c")
	plain := at.Tar(at.Layout([]at.Desc{img.Desc}, img.Blobs)...)
	xzed := packed(t, plain, func(w io.Writer) (io.WriteCloser, error) { return xz.NewWriter(w) })
	for name, data := range map[string][]byte{"none": plain, "gzip": gz(t, plain), "zstd": zst(t, plain), "xz": xzed, "zstd in gzip": gz(t, zst(t, plain))} {
		t.Run(name, func(t *testing.T) {
			if a, _ := mustRead(t, data, "c.tar"); a.Images[0].Variants[0].Manifest.Digest != at.Digest(img.Manifest) {
				t.Errorf("read %+v", a)
			}
		})
		if name != "none" {
			refused(t, data[:len(data)/2], "damaged or incomplete")
		}
	}
	refused(t, gz(t, gz(t, gz(t, plain))), "more than twice")
	// The standard library writes no bzip2: this is an empty tar's worth of
	// something else, which is read and found to be no tar.
	stream, _ := hex.DecodeString("425a6839314159265359555a44f70000021980400010001264c0102000220069ea100305d3b62183c5dc914e14241556913dc0")
	if compressionOf(stream) != compressionBzip2 {
		t.Error("bzip2 is not recognized")
	}
	refused(t, stream, "not a tar archive")
}

// tar -c of a folder, with what macOS adds to it.
func TestArchiveInFolder(t *testing.T) {
	img := at.OCIImage("linux/amd64", "f")
	entries := []at.Entry{{Name: "./out/", Typeflag: tar.TypeDir}, at.File("./._out", []byte("x")), at.File("./out/.DS_Store", []byte("x"))}
	for _, e := range at.Layout([]at.Desc{img.Desc}, img.Blobs) {
		e.Name = "./out/" + e.Name
		entries = append(entries, e)
	}
	if a, _ := mustRead(t, at.Tar(entries...), "f.tar"); len(a.Images) != 1 {
		t.Errorf("archive = %+v", a)
	}
}

func TestRefusals(t *testing.T) {
	img := at.OCIImage("linux/amd64", "r")
	layerName := at.BlobName(at.Layer("r"))
	damaged, missing := map[string][]byte{}, map[string][]byte{}
	for name, data := range img.Blobs {
		damaged[name] = data
		if name != layerName {
			missing[name] = data
		}
	}
	damaged[layerName] = []byte("not what it was")
	inner := at.Index()
	nested := at.Index(at.Describe(at.IndexType, inner))
	many := make([]at.Entry, maxEntries+1)
	for i := range many {
		many[i] = at.File(fmt.Sprintf("f%d", i), nil)
	}
	config := at.Config("linux/amd64", at.Layer("r"))
	saved := func(layers ...string) at.Entry {
		return at.File("manifest.json", at.JSON([]at.Saved{{Config: "c.json", Layers: layers}}))
	}
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"file system", at.Tar(at.File("etc/passwd", []byte("root")), at.File("bin/ls", nil)), "docker export"},
		{"file system in a folder", at.Tar(at.File("rootfs/usr/bin/env", nil)), "docker export"},
		{"device", at.Tar(at.Entry{Name: "dev/null", Typeflag: tar.TypeChar}), "docker export"},
		{"file system with absolute links", at.Tar(at.Symlink("bin/arch", "/bin/busybox"), at.Symlink("bin/sh", "/bin/busybox")), "docker export"},
		{"too many files", at.Tar(many...), "more than 10000 files"},
		{"docker before 1.10", at.Tar(at.File("repositories", []byte(`{}`)), at.File("abc/layer.tar", nil)), "older than 1.10"},
		{"dir: copy", at.Tar(at.File("manifest.json", []byte(`{"schemaVersion":2}`)), at.File("version", []byte("1.1"))), "dir: copy"},
		{"nothing", at.Tar(at.File("readme.txt", []byte("hi"))), "no image in the archive"},
		{"sif", append([]byte("#!/usr/bin/env run-singularity\n\x00"), make([]byte, 600)...), "SIF"},
		{"squashfs", append([]byte("hsqs"), make([]byte, 600)...), "squashfs"},
		{"zip", append([]byte("PK\x03\x04"), make([]byte, 600)...), "zip"},
		{"junk", bytes.Repeat([]byte("junk"), 300), "not a tar archive"},
		{"empty", nil, "not a tar archive"},
		{"leaving", at.Tar(at.File("../x", nil)), "outside"},
		{"absolute", at.Tar(at.File("/etc/x", nil)), "outside"},
		{"no index.json", at.Tar(at.File("oci-layout", []byte(`{}`))), "no index.json"},
		{"damaged blob", at.Tar(at.Layout([]at.Desc{img.Desc}, damaged)...), "damaged"},
		{"missing layer", at.Tar(at.Layout([]at.Desc{img.Desc}, missing)...), "not have all layers"},
		{"missing manifest", at.Tar(at.Layout([]at.Desc{img.Desc})...), "lacks the manifest"},
		{"nested index", at.Tar(at.Layout([]at.Desc{at.Describe(at.IndexType, nested)},
			map[string][]byte{at.BlobName(nested): nested, at.BlobName(inner): inner})...), "index inside an index"},
		{"layer count", at.Tar(at.File("c.json", config), saved()), "damaged"},
		{"docker save without its layer", at.Tar(at.File("c.json", config), saved("l.tar")), "incomplete"},
		{"layer linked outside", at.Tar(at.File("c.json", config), at.Symlink("x/l.tar", "../../l.tar"), saved("x/l.tar")), "links outside"},
	} {
		t.Run(c.name, func(t *testing.T) { refused(t, c.data, c.want) })
	}
}

func TestReadStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, bytes.NewReader(at.DockerSave()), t.TempDir(), "x.tar"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestCanonicalPlatform(t *testing.T) {
	for in, want := range map[string]string{"linux/x86_64": "linux/amd64", "linux/aarch64": "linux/arm64", "Linux/arm64/v8": "linux/arm64",
		"linux/arm": "linux/arm/v7", "linux/arm/v6": "linux/arm/v6", "linux/386": "linux/386", "": ""} {
		if got := CanonicalPlatform(in); got != want {
			t.Errorf("CanonicalPlatform(%q) = %q, want %q", in, got, want)
		}
	}
}
