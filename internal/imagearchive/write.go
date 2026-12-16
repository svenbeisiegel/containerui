package imagearchive

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Write writes an image for one platform as an archive an engine loads,
// under the given references (as NormalizeTag returns them). dir is the
// folder the archive was read into.
//
// It is always a docker save, which every engine loads, also docker's
// classic image store, which does not know the OCI layout. With layout, the
// image's own manifest is added as an OCI layout if there is one, as docker
// save does since 25: docker's containerd image store reads that one, and
// the image keeps its digest.
func Write(w io.Writer, dir string, v Variant, tags []string, layout bool) error {
	layout = layout && v.Manifest != nil
	tw := tar.NewWriter(w)
	for _, b := range v.blobs() {
		if v.Manifest != nil && b.Digest == v.Manifest.Digest && !layout {
			continue
		}
		if err := writeBlob(tw, dir, b); err != nil {
			return err
		}
	}
	if layout {
		d := descriptor{MediaType: v.Manifest.MediaType, Digest: v.Manifest.Digest, Size: v.Manifest.Size}
		index := manifestDoc{SchemaVersion: 2, MediaType: typeOCIIndex, Manifests: []descriptor{}}
		for _, tag := range tags {
			d.Annotations = map[string]string{annotationName: tag, annotationRefName: tag[strings.LastIndex(tag, ":")+1:]}
			index.Manifests = append(index.Manifests, d)
		}
		if err := writeJSON(tw, "oci-layout", map[string]string{"imageLayoutVersion": "1.0.0"}); err != nil {
			return err
		}
		if err := writeJSON(tw, "index.json", index); err != nil {
			return err
		}
	}
	entry := dockerEntry{Config: blobName(v.Config.Digest), RepoTags: tags, Layers: []string{}}
	for _, l := range v.Layers {
		entry.Layers = append(entry.Layers, blobName(l.Digest))
	}
	if err := writeJSON(tw, "manifest.json", []dockerEntry{entry}); err != nil {
		return err
	}
	return tw.Close()
}

func writeBlob(tw *tar.Writer, dir string, b Blob) error {
	f, err := os.Open(filepath.Join(dir, filepath.Base(b.File)))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := tw.WriteHeader(&tar.Header{Name: blobName(b.Digest), Typeflag: tar.TypeReg, Mode: 0o644, Size: b.Size}); err != nil {
		return err
	}
	n, err := io.Copy(tw, f)
	if err == nil && n != b.Size {
		err = fmt.Errorf("%s has %d bytes, not %d", b.Digest, n, b.Size)
	}
	return err
}

func writeJSON(tw *tar.Writer, name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
		return err
	}
	_, err = tw.Write(data)
	return err
}
