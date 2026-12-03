package static_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	webstatic "github.com/lufox-digital/ldap-selfservice-password-changer/internal/web/static"
)

func TestContentVersionChangesWithContent(t *testing.T) {
	globs := []string{"js/*.js", "*.css"}
	files := func(script, css, logo string) fstest.MapFS {
		return fstest.MapFS{
			"js/app.js":  {Data: []byte(script)},
			"styles.css": {Data: []byte(css)},
			"logo.webp":  {Data: []byte(logo)},
		}
	}
	version := func(fsys fstest.MapFS) string {
		t.Helper()
		v, err := webstatic.ContentVersion(fsys, globs)
		require.NoError(t, err)
		return v
	}

	base := version(files("a", "b", "c"))
	assert.Len(t, base, 16)

	assert.NotEqual(t, base, version(files("a2", "b", "c")), "a changed script must change the version")
	assert.NotEqual(t, base, version(files("a", "b2", "c")), "a changed stylesheet must change the version")
	assert.Equal(t, base, version(files("a", "b", "c2")), "files outside the globs must not change the version")
	assert.NotEqual(t, base, version(files("ab", "", "c")), "moving bytes between files must change the version")
}

func TestAssetPathPointsAtEmbeddedFile(t *testing.T) {
	prefix := webstatic.VersionedPrefix + webstatic.AssetVersion() + "/"
	path := webstatic.AssetPath("js/app.js")
	require.True(t, strings.HasPrefix(path, prefix), path)

	f, err := webstatic.Static.Open(strings.TrimPrefix(path, prefix))
	require.NoError(t, err)
	assert.NoError(t, f.Close())
}

func TestIsVersioned(t *testing.T) {
	for name, want := range map[string]bool{
		"js/app.js":                        true,
		"styles.css":                       true,
		"companion/keyholder-login.js":     true,
		"companion/vendor/three.module.js": true,
		"logo.webp":                        false,
		"favicon.ico":                      false,
		"companion/README.md":              false,
		"js/../logo.webp":                  false,
	} {
		assert.Equal(t, want, webstatic.IsVersioned(name), name)
	}
}
