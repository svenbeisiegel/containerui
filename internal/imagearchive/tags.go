package imagearchive

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/svenbeisiegel/containerui/internal/registry"
)

// Extensions are what the names of image archives end in.
var Extensions = []string{".tar", ".tar.gz", ".tgz", ".tar.zst", ".tzst", ".tar.xz", ".txz", ".tar.bz2", ".tbz2", ".tbz"}

// NormalizeTag checks a reference to import an image under and writes it in
// full, as registry/repository:tag; without a tag it is latest. A digest
// cannot be chosen, so it is refused.
func NormalizeTag(ref string) (string, error) {
	r, err := registry.ParseRef(ref)
	if err != nil {
		return "", fmt.Errorf("%q is not an image name: use lowercase letters, digits and separators, as in myapp:1.0 or registry.example.com/team/myapp:1.0", strings.TrimSpace(ref))
	}
	if r.Digest != "" {
		return "", fmt.Errorf("%q names a digest; use a tag, as in myapp:1.0", strings.TrimSpace(ref))
	}
	return r.String(), nil
}

// FamiliarTag shortens a reference the way docker shows it:
// docker.io/library/alpine:3.20 is alpine:3.20.
func FamiliarTag(ref string) string {
	if s, ok := strings.CutPrefix(ref, "docker.io/library/"); ok {
		return s
	}
	s, _ := strings.CutPrefix(ref, "docker.io/")
	return s
}

var (
	tagAloneRe   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	notRepoChars = regexp.MustCompile(`[^a-z0-9]+`)
)

// fileRepository is the repository the name of the archive suggests for an
// image without one: "My Service.tar.gz" is my-service.
func fileRepository(file string) string {
	name := strings.ToLower(path.Base(strings.ReplaceAll(file, `\`, "/")))
	longest := ""
	for _, ext := range Extensions {
		if strings.HasSuffix(name, ext) && len(ext) > len(longest) {
			longest = ext
		}
	}
	name = strings.Trim(notRepoChars.ReplaceAllString(strings.TrimSuffix(name, longest), "-"), "-")
	if name == "" {
		return "image"
	}
	return name
}

// suggestTags sets the references the images are imported under by default:
// their full names, the archive's own name with a tag that comes alone, and
// a name of its own for an image without any.
func (a *reader) suggestTags() {
	repo := fileRepository(a.name)
	taken := map[string]bool{}
	for i := range a.out.Images {
		img := &a.out.Images[i]
		for _, name := range img.Names {
			switch {
			case strings.ContainsAny(name, "/:@") || a.out.Format == FormatDocker:
			case tagAloneRe.MatchString(name):
				name = repo + ":" + name
			}
			tag, err := NormalizeTag(name)
			if err != nil || taken[tag] || slices.Contains(img.Tags, FamiliarTag(tag)) {
				continue
			}
			taken[tag] = true
			img.Tags = append(img.Tags, FamiliarTag(tag))
		}
	}
	for i := range a.out.Images {
		img := &a.out.Images[i]
		if len(img.Tags) > 0 {
			continue
		}
		for n := 1; ; n++ {
			name := repo
			if n > 1 {
				name = fmt.Sprintf("%s-%d", repo, n)
			}
			if tag, err := NormalizeTag(name + ":latest"); err == nil && !taken[tag] {
				taken[tag] = true
				img.Tags = []string{FamiliarTag(tag)}
				break
			} else if err != nil {
				repo = "image"
			}
		}
	}
}
