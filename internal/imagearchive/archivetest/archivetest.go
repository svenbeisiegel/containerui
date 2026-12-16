// Package archivetest builds image archives for tests, laid out the way the
// container tools write them.
package archivetest

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// Entry is one entry of a tar.
type Entry struct {
	Name     string
	Body     []byte
	Typeflag byte
	Link     string
}

func File(name string, body []byte) Entry {
	return Entry{Name: name, Body: body, Typeflag: tar.TypeReg}
}

func Symlink(name, target string) Entry {
	return Entry{Name: name, Typeflag: tar.TypeSymlink, Link: target}
}

// Tar writes entries as a tar.
func Tar(entries ...Entry) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		if err := w.WriteHeader(&tar.Header{Name: e.Name, Typeflag: e.Typeflag, Linkname: e.Link, Mode: 0o755, Size: int64(len(e.Body))}); err != nil {
			panic(err)
		}
		if _, err := w.Write(e.Body); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// JSON encodes v.
func JSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// Digest is the sha256 digest of data.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// BlobName is where an OCI layout keeps data.
func BlobName(data []byte) string {
	return "blobs/sha256/" + strings.TrimPrefix(Digest(data), "sha256:")
}

// Layer is a layer holding one file, named after salt.
func Layer(salt string) []byte {
	return Tar(File("app/"+salt, []byte("content of "+salt)))
}

// Config is the configuration of an image for a platform (os/arch).
func Config(platform string, layers ...[]byte) []byte {
	os, arch, _ := strings.Cut(platform, "/")
	ids := []string{}
	for _, l := range layers {
		ids = append(ids, Digest(l))
	}
	return JSON(map[string]any{"os": os, "architecture": arch, "rootfs": map[string]any{"type": "layers", "diff_ids": ids}})
}

// Desc is a descriptor of an OCI layout.
type Desc map[string]any

func Describe(mediaType string, data []byte) Desc {
	return Desc{"mediaType": mediaType, "digest": Digest(data), "size": len(data)}
}

// Named returns the descriptor with annotations (key, value, ...).
func (d Desc) Named(kv ...string) Desc {
	out, ann := Desc{}, map[string]string{}
	for k, v := range d {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		ann[kv[i]] = kv[i+1]
	}
	out["annotations"] = ann
	return out
}

// Annotations that name an image, and the media types of an OCI layout.
const (
	ContainerdName = "io.containerd.image.name"
	RefName        = "org.opencontainers.image.ref.name"

	IndexType    = "application/vnd.oci.image.index.v1+json"
	ManifestType = "application/vnd.oci.image.manifest.v1+json"
	ConfigType   = "application/vnd.oci.image.config.v1+json"
	LayerType    = "application/vnd.oci.image.layer.v1.tar"
)

// Image is an image of an OCI layout: its descriptor and its blobs, by
// name in the layout.
type Image struct {
	Desc     Desc
	Manifest []byte
	Blobs    map[string][]byte
}

// OCIImage builds an image with one layer.
func OCIImage(platform, salt string) Image {
	layer := Layer(salt)
	return ImageOf(platform, Config(platform, layer), ConfigType, LayerType, layer)
}

// ImageOf builds a manifest of a configuration and a layer of given types.
func ImageOf(platform string, config []byte, configType, layerType string, layer []byte) Image {
	manifest := JSON(map[string]any{"schemaVersion": 2, "mediaType": ManifestType,
		"config": Describe(configType, config), "layers": []Desc{Describe(layerType, layer)}})
	desc := Describe(ManifestType, manifest)
	if platform != "" {
		os, arch, _ := strings.Cut(platform, "/")
		desc["platform"] = map[string]string{"os": os, "architecture": arch}
	}
	return Image{Desc: desc, Manifest: manifest, Blobs: map[string][]byte{
		BlobName(layer): layer, BlobName(config): config, BlobName(manifest): manifest}}
}

// Index is an index of images.
func Index(descs ...Desc) []byte {
	return JSON(map[string]any{"schemaVersion": 2, "mediaType": IndexType, "manifests": descs})
}

// Layout are the entries of an OCI layout whose index.json names descs.
func Layout(descs []Desc, blobs ...map[string][]byte) []Entry {
	out := []Entry{File("oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)), File("index.json", Index(descs...))}
	seen := map[string]bool{}
	for _, set := range blobs {
		for name, data := range set {
			if !seen[name] {
				seen[name] = true
				out = append(out, File(name, data))
			}
		}
	}
	return out
}

// Saved is one image of a docker save.
type Saved struct {
	Config   string
	RepoTags []string
	Layers   []string
}

// DockerSave is what docker save wrote before version 25 for two images:
// alpine:latest for linux/amd64, and localhost/foo:1, also named
// registry.example.com:5000/team/foo:2, for linux/arm64. They share a layer
// through a link.
func DockerSave() []byte {
	a, b := Layer("a"), Layer("b")
	c1, c2 := Config("linux/amd64", a), Config("linux/arm64", a, b)
	return Tar(File("v1a/VERSION", []byte("1.0")), File("v1a/layer.tar", a), File("v1b/layer.tar", b),
		Symlink("v1c/layer.tar", "../v1a/layer.tar"), File("c1.json", c1), File("c2.json", c2),
		File("repositories", []byte(`{}`)),
		File("manifest.json", JSON([]Saved{
			{Config: "c1.json", RepoTags: []string{"alpine:latest"}, Layers: []string{"v1a/layer.tar"}},
			{Config: "c2.json", RepoTags: []string{"localhost/foo:1", "registry.example.com:5000/team/foo:2"}, Layers: []string{"v1c/layer.tar", "v1b/layer.tar"}},
		})))
}
