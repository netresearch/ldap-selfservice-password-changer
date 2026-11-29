package static

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"sync"
)

// VersionedPrefix is the URL path under which the scripts and the stylesheet
// are served with a content version, as VersionedPrefix + AssetVersion() + "/".
const VersionedPrefix = "/static/v/"

// versionLength is the number of hex characters of the content hash used in
// the URL.
const versionLength = 16

// versionedGlobs lists the embedded files that change with each release of
// the templates. None of them can be replaced by the branding overlay, so the
// embedded copy is what every request gets.
var versionedGlobs = []string{
	"js/*.js",
	"*.css",
	"companion/*.js",
	"companion/*.css",
	"companion/vendor/*.js",
}

// AssetVersion returns a hash of the embedded scripts and stylesheet.
//
// The templates reference these files through AssetPath, so every release that
// changes them gets new URLs. A browser then cannot run a script or stylesheet
// cached from an earlier release against templates from a newer one, and the
// versioned files can be cached without revalidation.
var AssetVersion = sync.OnceValue(func() string {
	version, err := contentVersion(Static, versionedGlobs)
	if err != nil {
		// The files are embedded at build time; failing to read them means the
		// binary itself is broken, and serving pages without assets is worse
		// than not starting.
		panic("static: hash embedded assets: " + err.Error())
	}
	return version
})

// AssetPath returns the versioned URL of an embedded file, for example
// AssetPath("js/app.js").
func AssetPath(name string) string {
	return VersionedPrefix + AssetVersion() + "/" + name
}

// IsVersioned reports whether name, a path relative to the static root, is
// covered by AssetVersion and may be served under a versioned URL.
func IsVersioned(name string) bool {
	for _, pattern := range versionedGlobs {
		// The patterns are constants, so Match cannot report ErrBadPattern.
		if ok, err := path.Match(pattern, name); err == nil && ok {
			return true
		}
	}
	return false
}

func contentVersion(fsys fs.FS, globs []string) (string, error) {
	var names []string
	for _, pattern := range globs {
		matches, err := fs.Glob(fsys, pattern)
		if err != nil {
			return "", fmt.Errorf("glob %s: %w", pattern, err)
		}
		names = append(names, matches...)
	}
	sort.Strings(names)

	h := sha256.New()
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		// Name and length frame each file, so moving bytes from one file to
		// another changes the hash.
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strconv.Itoa(len(data))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
	}

	return hex.EncodeToString(h.Sum(nil))[:versionLength], nil
}
