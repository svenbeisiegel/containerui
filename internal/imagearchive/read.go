// Package imagearchive reads the files that docker save, podman save,
// skopeo copy, ctr images export, nerdctl save, crane pull and their kind
// write, and writes one image of such a file in the form a container engine
// loads.
//
// An image archive is a tar, often compressed, in one of two formats:
//
//	OCI image layout   oci-layout, index.json, blobs/<alg>/<hex>
//	docker save        manifest.json, an array of {Config, RepoTags, Layers}
//
// docker save writes both since version 25; the layout is the one read
// then, since it keeps the manifests and so the digests of the images.
//
// The entries of a tar come in any order, and docker save's manifest.json
// comes last, so what an archive holds is known only once all of it has been
// read. It is read once: every file is staged in a folder while it is
// hashed, and what is written later comes from there.
package imagearchive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// The formats an archive may be in.
const (
	FormatOCI    = "oci"
	FormatDocker = "docker"
)

// The kinds of compression an archive may come in.
const (
	compressionGzip  = "gzip"
	compressionZstd  = "zstd"
	compressionXz    = "xz"
	compressionBzip2 = "bzip2"
)

const (
	// maxEntries bounds the files of an archive. An image has a file per
	// layer and a few more; tens of thousands are a container's file system.
	maxEntries = 10000
	// maxImages bounds the images one archive offers.
	maxImages = 256
	// maxPath is the longest name an entry may have.
	maxPath = 1024
	// maxLinks is how many links a name may go through.
	maxLinks = 8
	// maxCompression is how many layers of compression are taken off: a
	// gzip of a zstd is still an archive someone made, a third is not.
	maxCompression = 2
	// maxManifest and maxConfig bound the documents read into memory.
	maxManifest = 4 << 20
	maxConfig   = 16 << 20
	// zstdWindow is the largest window a zstd stream may ask for, which
	// zstd --long=28 writes.
	zstdWindow = 1 << 28
)

// ErrInvalid is wrapped by the errors about a file that is no image archive
// or a damaged one. The message says why, for the user.
var ErrInvalid = errors.New("invalid image archive")

func invalid(format string, args ...any) error {
	return &invalidError{msg: fmt.Sprintf(format, args...)}
}

type invalidError struct{ msg string }

func (e *invalidError) Error() string { return e.msg }
func (e *invalidError) Unwrap() error { return ErrInvalid }

// errMissing is a file the archive does not have.
var errMissing = errors.New("not in the archive")

// Archive is what reading an archive found. Its blobs are files of the
// folder it was read into; the rest can be kept as JSON.
type Archive struct {
	Format string  `json:"format"`
	Images []Image `json:"images"`
	// Skipped counts what the archive holds that no engine can run:
	// signatures, attestations, SBOMs and other artifacts.
	Skipped int `json:"skipped,omitempty"`
}

// Image is an image an archive holds, for one or more platforms.
type Image struct {
	// Names are the references the archive names the image by, as it writes
	// them: a full reference, or a tag alone.
	Names []string `json:"names,omitempty"`
	// Tags are the references to import it under by default.
	Tags []string `json:"tags,omitempty"`
	// Variants are the platforms the archive has all of, in its order.
	Variants []Variant `json:"variants"`
	// Incomplete counts the platforms the image is for but the archive
	// does not have.
	Incomplete int `json:"incomplete,omitempty"`
}

// Variant is an image for one platform.
type Variant struct {
	Platform string `json:"platform"` // os/arch[/variant][:os version], "" if unknown
	Config   Blob   `json:"config"`
	Layers   []Blob `json:"layers"`
	// Manifest is the image's own manifest; nil for a docker save, which
	// has none.
	Manifest *Blob `json:"manifest,omitempty"`
}

// Blob is a file of an archive as it was staged.
type Blob struct {
	MediaType string `json:"mediaType,omitempty"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	File      string `json:"file"` // name in the folder the archive was read into
}

// Variant returns the image for a platform.
func (i Image) Variant(platform string) (Variant, bool) {
	for _, v := range i.Variants {
		if v.Platform == platform {
			return v, true
		}
	}
	return Variant{}, false
}

// blobs are the files of a variant, each once.
func (v Variant) blobs() []Blob {
	all := []Blob{v.Config}
	if v.Manifest != nil {
		all = append(all, *v.Manifest)
	}
	all = append(all, v.Layers...)
	var out []Blob
	seen := map[string]bool{}
	for _, b := range all {
		if !seen[b.Digest] {
			seen[b.Digest] = true
			out = append(out, b)
		}
	}
	return out
}

// Size is how many bytes the image has in the archive.
func (v Variant) Size() int64 {
	var n int64
	for _, b := range v.blobs() {
		n += b.Size
	}
	return n
}

// staged is a file of the archive in the folder.
type staged struct {
	file   string
	size   int64
	sha256 string
	sha512 string // only for a file under blobs/sha512
}

type reader struct {
	dir    string
	name   string
	files  map[string]*staged
	links  map[string]string
	blobs  map[string]*staged // by sha256 digest
	prefix string
	out    Archive
}

// Read reads an archive, staging its files in dir, which must be empty, and
// finds the images in it. name is the name of the file, which an image
// without a name of its own is named after. A file that is no image archive,
// or a damaged one, is an error wrapping ErrInvalid; dir is then left empty.
func Read(ctx context.Context, r io.Reader, dir, name string) (*Archive, error) {
	a := &reader{dir: dir, name: name, files: map[string]*staged{}, links: map[string]string{}, blobs: map[string]*staged{}}
	err := a.read(ctx, r)
	if err == nil {
		err = a.resolve()
	}
	if err != nil {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
		return nil, err
	}
	a.suggestTags()
	return &a.out, nil
}

// ---- the tar ----

// contextReader stops a read once its context is done.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// compressionOf names the compression a stream starts with, "" for none.
func compressionOf(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		return compressionGzip
	case bytes.HasPrefix(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return compressionZstd
	case bytes.HasPrefix(head, []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}):
		return compressionXz
	case bytes.HasPrefix(head, []byte("BZh")):
		return compressionBzip2
	}
	return ""
}

func decompress(kind string, r io.Reader) (io.Reader, func(), error) {
	switch kind {
	case compressionGzip:
		zr, err := gzip.NewReader(r)
		if err != nil {
			return nil, nil, err
		}
		return zr, func() { _ = zr.Close() }, nil
	case compressionZstd:
		zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(zstdWindow))
		if err != nil {
			return nil, nil, err
		}
		return zr, zr.Close, nil
	case compressionXz:
		zr, err := xz.NewReader(r)
		return zr, func() {}, err
	case compressionBzip2:
		return bzip2.NewReader(r), func() {}, nil
	}
	return nil, nil, fmt.Errorf("unknown compression %q", kind)
}

// openTar takes the compression off an archive and makes sure a tar is what
// is left. What else people take for an image is named, so that the error
// says what to do instead.
func openTar(ctx context.Context, r io.Reader) (io.Reader, func(), error) {
	var closers []func()
	closeAll := func() {
		for _, c := range slices.Backward(closers) {
			c()
		}
	}
	br := bufio.NewReaderSize(contextReader{ctx, r}, 64<<10)
	for level := 0; ; level++ {
		head, _ := br.Peek(512)
		kind := compressionOf(head)
		if kind == "" {
			break
		}
		if level == maxCompression {
			closeAll()
			return nil, nil, invalid("The file is compressed more than twice over.")
		}
		inner, done, err := decompress(kind, br)
		if err != nil {
			closeAll()
			return nil, nil, readError(ctx, "The file", err)
		}
		closers = append(closers, done)
		br = bufio.NewReaderSize(inner, 64<<10)
	}
	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		closeAll()
		return nil, nil, readError(ctx, "The file", err)
	}
	if isTarHeader(head) {
		return br, closeAll, nil
	}
	closeAll()
	switch {
	case bytes.HasPrefix(head, []byte("hsqs")):
		err = invalid("This is a squashfs file system, not an image archive.")
	case bytes.HasPrefix(head, []byte("#!/usr/bin/env run-singularity")) || (len(head) > 41 && string(head[32:41]) == "SIF_MAGIC"):
		err = invalid("This is a Singularity or Apptainer image (SIF), not a container image archive.")
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		err = invalid("A zip file cannot be imported. Save the image as a tar, with docker save or with skopeo copy to an oci-archive destination.")
	default:
		err = invalid("This is not a tar archive, plain or compressed with gzip, zstd, xz or bzip2.")
	}
	return nil, nil, err
}

// readError is a failed read of the upload: damage, unless the context
// ended or the disk is at fault.
func readError(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return err
	}
	return invalid("%s cannot be read, it may be damaged or incomplete: %v", what, err)
}

// isTarHeader reports whether a block is the header of a tar entry: one with
// the magic of ustar, or of the format before it, whose checksum is right.
func isTarHeader(block []byte) bool {
	if len(block) < 512 {
		return false
	}
	if string(block[257:262]) == "ustar" {
		return true
	}
	want, err := strconv.ParseInt(strings.Trim(string(block[148:156]), "\x00 "), 8, 64)
	if err != nil {
		return false
	}
	var sum int64
	for i, b := range block[:512] {
		if i >= 148 && i < 156 {
			b = ' '
		}
		sum += int64(b)
	}
	return sum == want
}

// errFileSystem is a tar of a container's file system, which is what people
// take for an image most often.
var errFileSystem = invalid("This is the file system of a container, as docker export writes it, not an image. Save the image with docker save instead.")

// fileSystemFile matches the files a container's file system has, at its
// root or one folder down, and an image archive never does.
var fileSystemFile = regexp.MustCompile(`^([^/]+/)?(etc/passwd|etc/os-release|bin/sh|usr/bin/.+|usr/lib/.+)$`)

// isFinderFile reports what macOS adds to a tar it makes of a folder.
func isFinderFile(name string) bool {
	base := path.Base(name)
	return strings.HasPrefix(base, "._") || base == ".DS_Store"
}

// cleanName is the name of an entry as a path inside the archive, or an
// error for one that would leave it. The root itself is "".
func cleanName(name string) (string, error) {
	if len(name) > maxPath || strings.ContainsRune(name, 0) {
		return "", invalid("The archive has a file with an unusable name.")
	}
	clean := path.Clean(strings.TrimPrefix(name, "./"))
	if strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", invalid("The archive names %q, which lies outside of it.", name)
	}
	if clean == "." {
		return "", nil
	}
	return clean, nil
}

// read stages every file of the archive.
func (a *reader) read(ctx context.Context, r io.Reader) error {
	stream, done, err := openTar(ctx, r)
	if err != nil {
		return err
	}
	defer done()
	tr := tar.NewReader(stream)
	names := map[string]bool{}
	for entries := 0; ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return readError(ctx, "The archive", err)
		}
		name, err := cleanName(h.Name)
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader || name == "" || isFinderFile(name) {
			continue
		}
		names[name] = true
		switch h.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return errFileSystem
		}
		if fileSystemFile.MatchString(name) {
			return errFileSystem
		}
		if entries++; entries > maxEntries {
			return invalid("The archive has more than %d files, which no image has.", maxEntries)
		}
		switch h.Typeflag {
		case tar.TypeReg:
			f, err := a.stage(ctx, tr, name, entries)
			if err != nil {
				return err
			}
			delete(a.links, name)
			a.files[name] = f
		case tar.TypeSymlink, tar.TypeLink:
			// A link that leaves the archive is kept as one that leads
			// nowhere: no image needs it, and a file system, which has such
			// links, is told apart by its names.
			target := ""
			if h.Typeflag == tar.TypeLink {
				target, _ = cleanName(h.Linkname)
			} else if !strings.HasPrefix(h.Linkname, "/") {
				target, _ = cleanName(path.Join(path.Dir(name), h.Linkname))
			}
			delete(a.files, name)
			a.links[name] = target
		default:
			return invalid("%s is an entry of a kind an image archive does not have.", name)
		}
	}
	a.prefix = commonPrefix(names)
	return nil
}

// stage copies a file of the archive into the folder, hashing it on the way.
func (a *reader) stage(ctx context.Context, r io.Reader, name string, n int) (*staged, error) {
	f := &staged{file: strconv.Itoa(n)}
	p := filepath.Join(a.dir, f.file)
	out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	writers := []io.Writer{out, sum}
	var sum512 hash.Hash
	if strings.Contains("/"+name, "/blobs/sha512/") {
		sum512 = sha512.New()
		writers = append(writers, sum512)
	}
	f.size, err = io.Copy(io.MultiWriter(writers...), r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, readError(ctx, name, err)
	}
	f.sha256 = "sha256:" + hex.EncodeToString(sum.Sum(nil))
	if sum512 != nil {
		f.sha512 = "sha512:" + hex.EncodeToString(sum512.Sum(nil))
	}
	// A file the archive has twice, under two names, is kept once.
	if had := a.blobs[f.sha256]; had != nil {
		_ = os.Remove(p)
		if had.sha512 == "" {
			had.sha512 = f.sha512
		}
		return had, nil
	}
	a.blobs[f.sha256] = f
	return f, nil
}

// commonPrefix is the folder, with its slash, that every entry of an archive
// is in: what tar -c of a folder writes, rather than of what is in it.
func commonPrefix(names map[string]bool) string {
	if names["oci-layout"] || names["index.json"] || names["manifest.json"] {
		return ""
	}
	first := ""
	for name := range names {
		top, _, _ := strings.Cut(name, "/")
		if first == "" {
			first = top
		}
		if top != first {
			return ""
		}
	}
	if first == "" {
		return ""
	}
	return first + "/"
}

// file finds a file of the archive by its name, through links.
func (a *reader) file(name string) (*staged, error) {
	clean, err := cleanName(name)
	if err != nil || clean == "" {
		return nil, invalid("%q is not a file of the archive.", name)
	}
	current := a.prefix + clean
	for range maxLinks + 1 {
		if f := a.files[current]; f != nil {
			return f, nil
		}
		target, ok := a.links[current]
		if !ok {
			return nil, fmt.Errorf("%s: %w", name, errMissing)
		}
		if target == "" {
			return nil, invalid("%s links outside the archive.", name)
		}
		current = target
	}
	return nil, invalid("%s goes through more than %d links.", name, maxLinks)
}

func (a *reader) has(name string) bool {
	_, err := a.file(name)
	return err == nil
}

// document reads a staged file that is a document, not a layer.
func (a *reader) document(f *staged, what string, limit int64) ([]byte, error) {
	if f.size > limit {
		return nil, invalid("%s is too large (%d bytes).", what, f.size)
	}
	return os.ReadFile(filepath.Join(a.dir, f.file))
}

// ---- what the archive holds ----

func (a *reader) resolve() error {
	if a.has("oci-layout") {
		a.out.Format = FormatOCI
		return a.resolveLayout()
	}
	if f, err := a.file("manifest.json"); err == nil {
		data, err := a.document(f, "The manifest.json of the archive", maxManifest)
		if err != nil {
			return err
		}
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
			a.out.Format = FormatDocker
			return a.resolveDocker(data)
		}
		if a.has("version") {
			return invalid("This is a dir: copy of skopeo or podman (docker-dir), which cannot be imported. Copy the image to oci-archive: or docker-archive: instead.")
		}
		return invalid("The manifest.json of the archive is not the one docker save writes.")
	}
	if a.has("repositories") {
		return invalid("This archive was saved by a Docker older than 1.10 and has no manifest.json. Load it into a current Docker and save it again.")
	}
	return invalid("There is no image in the archive: it has neither the oci-layout and index.json of an OCI layout nor the manifest.json of docker save.")
}

// layoutBlob finds a blob of an OCI layout. One that is not what its name
// says is damage; one that is not there is errMissing.
func (a *reader) layoutBlob(d descriptor) (Blob, error) {
	if !digestRe.MatchString(d.Digest) {
		return Blob{}, invalid("The archive refers to a blob by an unusable digest, %q.", d.Digest)
	}
	f, err := a.file(blobName(d.Digest))
	if err != nil {
		return Blob{}, err
	}
	if f.sha256 != d.Digest && f.sha512 != d.Digest || f.size != d.Size {
		return Blob{}, invalid("The archive is damaged: %s is not what its name says.", d.Digest)
	}
	return Blob{MediaType: d.MediaType, Digest: d.Digest, Size: f.size, File: f.file}, nil
}

// blobName is where an OCI layout keeps a blob.
func blobName(digest string) string {
	alg, encoded, _ := strings.Cut(digest, ":")
	return "blobs/" + alg + "/" + encoded
}

func (a *reader) layoutManifest(d descriptor) (manifestDoc, Blob, error) {
	b, err := a.layoutBlob(d)
	if err != nil {
		return manifestDoc{}, b, err
	}
	body, err := a.document(&staged{file: b.File, size: b.Size}, "The manifest "+d.Digest, maxManifest)
	if err != nil {
		return manifestDoc{}, b, err
	}
	doc, mediaType, err := decodeManifest(body, d.MediaType)
	if err != nil {
		return doc, b, invalid("The manifest %s cannot be read: %v", d.Digest, err)
	}
	b.MediaType = mediaType
	return doc, b, nil
}

// resolveLayout finds the images of an OCI layout: what its index.json names.
func (a *reader) resolveLayout() error {
	f, err := a.file("index.json")
	if errors.Is(err, errMissing) {
		return invalid("The archive is incomplete: its OCI layout has no index.json.")
	}
	if err != nil {
		return err
	}
	body, err := a.document(f, "The index.json of the archive", maxManifest)
	if err != nil {
		return err
	}
	index, mediaType, err := decodeManifest(body, typeOCIIndex)
	if err != nil || !isIndex(mediaType) {
		return invalid("The index.json of the archive cannot be read.")
	}
	// docker save lists an image once for each of its tags, so an image is
	// its digest, and its names are all of those it is listed by.
	at := map[string]int{} // image by digest, -1: none
	for _, entry := range index.Manifests {
		i, seen := at[entry.Digest]
		if !seen {
			img, ok, err := a.layoutImage(entry)
			if err != nil {
				return err
			}
			i = -1
			if ok {
				if len(a.out.Images) == maxImages {
					return invalid("The archive holds more than %d images.", maxImages)
				}
				i = len(a.out.Images)
				a.out.Images = append(a.out.Images, img)
			} else {
				a.out.Skipped++
			}
			at[entry.Digest] = i
		}
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(entry.Annotations[annotationName])
		if name == "" {
			name = strings.TrimSpace(entry.Annotations[annotationRefName])
		}
		if img := &a.out.Images[i]; name != "" && !slices.Contains(img.Names, name) {
			img.Names = append(img.Names, name)
		}
	}
	if len(a.out.Images) == 0 {
		if a.out.Skipped > 0 {
			return invalid("The archive holds no container image, only signatures, attestations or other artifacts.")
		}
		return invalid("The index.json of the archive names no image.")
	}
	return nil
}

// layoutImage reads one image of an OCI layout. Of an index, the platforms
// the archive has all of are kept: containerd exports the index an image was
// pulled with whole, with only the platforms it was asked for. ok is false
// for what is not an image but, for example, a signature.
func (a *reader) layoutImage(d descriptor) (img Image, ok bool, err error) {
	doc, blob, err := a.layoutManifest(d)
	if errors.Is(err, errMissing) {
		return img, false, invalid("The archive is incomplete: it lacks the manifest %s.", d.Digest)
	}
	if err != nil {
		return img, false, err
	}
	if !isIndex(blob.MediaType) {
		if !runnable(doc) {
			return img, false, nil
		}
		v, err := a.layoutVariant(d, doc, blob)
		if errors.Is(err, errMissing) {
			return img, false, invalid("The archive is incomplete: it does not have all layers of the image %s.", d.Digest)
		}
		if err != nil {
			return img, false, err
		}
		img.Variants = []Variant{v}
		return img, true, nil
	}
	images := false
	for _, entry := range doc.Manifests {
		if entry.Annotations[annotationRefType] != "" || entry.Platform != nil && !entry.Platform.known() {
			continue // an attestation of buildx
		}
		child, childBlob, err := a.layoutManifest(entry)
		if errors.Is(err, errMissing) {
			images = true
			img.Incomplete++
			continue
		}
		if err != nil {
			return img, false, err
		}
		if isIndex(childBlob.MediaType) {
			return img, false, invalid("The archive has an index inside an index, which is not supported.")
		}
		if !runnable(child) {
			continue
		}
		images = true
		v, err := a.layoutVariant(entry, child, childBlob)
		if errors.Is(err, errMissing) {
			img.Incomplete++
			continue
		}
		if err != nil {
			return img, false, err
		}
		if _, had := img.Variant(v.Platform); !had {
			img.Variants = append(img.Variants, v)
		}
	}
	if images && len(img.Variants) == 0 {
		return img, false, invalid("The archive is incomplete: it holds none of the platforms of the image %s.", d.Digest)
	}
	return img, images, nil
}

// layoutVariant collects the blobs of an image of an OCI layout.
func (a *reader) layoutVariant(d descriptor, doc manifestDoc, manifest Blob) (Variant, error) {
	v := Variant{Manifest: &manifest}
	var err error
	if v.Config, err = a.layoutBlob(*doc.Config); err != nil {
		return v, err
	}
	for _, l := range doc.Layers {
		b, err := a.layoutBlob(l)
		if err != nil {
			return v, err
		}
		v.Layers = append(v.Layers, b)
	}
	if d.Platform != nil && d.Platform.known() {
		v.Platform = d.Platform.key()
		return v, nil
	}
	cfg, err := a.config(&staged{file: v.Config.File, size: v.Config.Size}, "The configuration of "+d.Digest)
	if err != nil {
		return v, err
	}
	if cfg.known() {
		v.Platform = cfg.key()
	}
	return v, nil
}

// imageConfig is the part of an image's configuration that is read.
type imageConfig struct {
	platform
	RootFS struct {
		DiffIDs []string `json:"diff_ids"`
	} `json:"rootfs"`
}

func (a *reader) config(f *staged, what string) (imageConfig, error) {
	var c imageConfig
	data, err := a.document(f, what, maxConfig)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, invalid("%s cannot be read: %v", what, err)
	}
	return c, nil
}

// resolveDocker finds the images of a docker save.
func (a *reader) resolveDocker(data []byte) error {
	var entries []dockerEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return invalid("The manifest.json of the archive cannot be read: %v", err)
	}
	if len(entries) == 0 {
		return invalid("The manifest.json of the archive names no image.")
	}
	if len(entries) > maxImages {
		return invalid("The archive holds more than %d images.", maxImages)
	}
	for i, entry := range entries {
		label := fmt.Sprintf("image %d", i+1)
		if len(entry.RepoTags) > 0 {
			label = entry.RepoTags[0]
		}
		img, err := a.dockerImage(entry, label)
		if errors.Is(err, errMissing) {
			return invalid("The archive is incomplete: it does not have all of %s (%v).", label, err)
		}
		if err != nil {
			return err
		}
		a.out.Images = append(a.out.Images, img)
	}
	return nil
}

func (a *reader) dockerImage(entry dockerEntry, label string) (Image, error) {
	var img Image
	f, err := a.file(entry.Config)
	if err != nil {
		return img, err
	}
	cfg, err := a.config(f, "The configuration of "+label)
	if err != nil {
		return img, err
	}
	if len(cfg.RootFS.DiffIDs) != len(entry.Layers) {
		return img, invalid("The archive is damaged: %s has %d layers where its configuration says %d.", label, len(entry.Layers), len(cfg.RootFS.DiffIDs))
	}
	v := Variant{Config: Blob{Digest: f.sha256, Size: f.size, File: f.file}}
	if cfg.known() {
		v.Platform = cfg.key()
	}
	for _, name := range entry.Layers {
		l, err := a.file(name)
		if err != nil {
			return img, err
		}
		// The engine checks each layer against the configuration.
		v.Layers = append(v.Layers, Blob{Digest: l.sha256, Size: l.size, File: l.file})
	}
	img.Variants = []Variant{v}
	for _, tag := range entry.RepoTags {
		if tag = strings.TrimSpace(tag); tag != "" && !slices.Contains(img.Names, tag) {
			img.Names = append(img.Names, tag)
		}
	}
	return img, nil
}
