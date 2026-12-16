package imagearchive

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The media types of manifests and indexes, in the OCI and the Docker
// formats.
const (
	typeOCIIndex       = "application/vnd.oci.image.index.v1+json"
	typeOCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	typeOCIConfig      = "application/vnd.oci.image.config.v1+json"
	typeDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	typeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	typeDockerConfig   = "application/vnd.docker.container.image.v1+json"
)

// What the media types of the layers of an image start with. A signature or
// an SBOM has layers of other types.
var layerTypes = []string{"application/vnd.oci.image.layer.", "application/vnd.docker.image.rootfs."}

// The annotations that name an image in an index.json.
const (
	annotationName    = "io.containerd.image.name"          // containerd's full reference
	annotationRefName = "org.opencontainers.image.ref.name" // a full reference or a tag alone
	// annotationRefType marks the attestations buildx adds to an index.
	annotationRefType = "vnd.docker.reference.type"
)

var digestRe = regexp.MustCompile(`^(sha256:[0-9a-f]{64}|sha512:[0-9a-f]{128})$`)

// descriptor refers to a blob of an OCI layout.
type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Platform    *platform         `json:"platform,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// manifestDoc is the part of a manifest or an index that is read. The OCI
// and the Docker formats share their fields.
type manifestDoc struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType,omitempty"`
	Config        *descriptor  `json:"config,omitempty"`
	Layers        []descriptor `json:"layers,omitempty"`
	Manifests     []descriptor `json:"manifests,omitempty"`
}

type platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant,omitempty"`
	OSVersion    string `json:"os.version,omitempty"`
}

// dockerEntry is one image of the manifest.json of docker save.
type dockerEntry struct {
	Config   string   `json:"Config"`
	RepoTags []string `json:"RepoTags"`
	Layers   []string `json:"Layers"`
}

// decodeManifest reads a manifest or an index; mediaType is what refers to
// it calls it, and is returned corrected by what the document says.
func decodeManifest(body []byte, mediaType string) (manifestDoc, string, error) {
	var doc manifestDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return doc, "", err
	}
	if doc.MediaType != "" {
		mediaType = doc.MediaType
	}
	if !isIndex(mediaType) && !isManifest(mediaType) {
		switch {
		case doc.Manifests != nil:
			mediaType = typeOCIIndex
		case doc.Config != nil:
			mediaType = typeOCIManifest
		}
	}
	switch {
	case !isIndex(mediaType) && !isManifest(mediaType):
		return doc, "", fmt.Errorf("unsupported manifest type %q", mediaType)
	case doc.SchemaVersion != 2:
		return doc, "", fmt.Errorf("schemaVersion is %d, not 2", doc.SchemaVersion)
	case isManifest(mediaType) && doc.Config == nil:
		return doc, "", fmt.Errorf("an image manifest without a configuration")
	}
	return doc, mediaType, nil
}

func isIndex(mediaType string) bool {
	return mediaType == typeOCIIndex || mediaType == typeDockerList
}

func isManifest(mediaType string) bool {
	return mediaType == typeOCIManifest || mediaType == typeDockerManifest
}

// runnable reports whether a manifest is an image an engine can run, rather
// than a signature, an attestation, an SBOM or another artifact. Some of
// those carry the configuration type of an image, so the layers count too.
func runnable(doc manifestDoc) bool {
	if doc.Config.MediaType != typeOCIConfig && doc.Config.MediaType != typeDockerConfig {
		return false
	}
	return !slices.ContainsFunc(doc.Layers, func(l descriptor) bool {
		return !slices.ContainsFunc(layerTypes, func(prefix string) bool { return strings.HasPrefix(l.MediaType, prefix) })
	})
}

func (p platform) known() bool {
	return p.OS != "" && p.Architecture != "" && p.OS != "unknown"
}

// key writes a platform the way docker does, os/arch/variant.
func (p platform) key() string {
	k := p.OS + "/" + p.Architecture
	if p.Variant != "" {
		k += "/" + p.Variant
	}
	k = CanonicalPlatform(k)
	if p.OSVersion != "" {
		k += ":" + p.OSVersion
	}
	return k
}

// CanonicalPlatform makes the spellings of os/arch/variant that mean the
// same thing the same: x86_64 is amd64, arm64 is v8 whether it says so or
// not, and arm is v7 unless it says otherwise.
func CanonicalPlatform(p string) string {
	parts := strings.SplitN(strings.ToLower(p), "/", 3)
	if len(parts) < 2 {
		return strings.ToLower(p)
	}
	os, arch, variant := parts[0], parts[1], ""
	if len(parts) == 3 {
		variant = parts[2]
	}
	switch arch {
	case "x86_64", "x86-64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	case "armhf":
		arch, variant = "arm", "v7"
	case "armel":
		arch, variant = "arm", "v6"
	}
	switch {
	case arch == "arm64" && variant == "v8", arch == "amd64" && variant == "v1":
		variant = ""
	case arch == "arm" && variant == "":
		variant = "v7"
	}
	if variant != "" {
		return os + "/" + arch + "/" + variant
	}
	return os + "/" + arch
}
