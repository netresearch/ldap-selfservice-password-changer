package templates_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/options"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/web/templates"
)

// formSubmitState is what the rendered page lets a browser do before the
// TypeScript handler has run: the method of the form and whether its submit
// button can be pressed.
type formSubmitState struct {
	method          string
	submitDisabled  bool
	submitNoRestore bool
	submitButtons   int
	hasNoscriptNote bool
}

func readFormSubmitState(t *testing.T, page []byte) formSubmitState {
	t.Helper()

	doc, err := html.Parse(strings.NewReader(string(page)))
	require.NoError(t, err)

	var state formSubmitState
	var walk func(n *html.Node, inForm bool)
	walk = func(n *html.Node, inForm bool) {
		if n.Type == html.ElementNode {
			switch {
			case n.Data == "form" && attr(n, "id") == "form":
				state.method = strings.ToLower(attr(n, "method"))
				inForm = true
			case inForm && n.Data == "button" && attr(n, "type") == "submit":
				state.submitButtons++
				state.submitDisabled = hasAttr(n, "disabled")
				state.submitNoRestore = attr(n, "autocomplete") == "off"
			case inForm && n.Data == "noscript":
				state.hasNoscriptNote = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inForm)
		}
	}
	walk(doc, false)

	return state
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

// TestFormsCannotSubmitFieldsInURL guards against the native form submit
// putting passwords into the query string. Without JavaScript, or before the
// handler is registered, a form without method="post" is sent as a GET to the
// current URL with every named field in the query.
func TestFormsCannotSubmitFieldsInURL(t *testing.T) {
	opts := &options.Opts{MinLength: 8, PasswordResetEnabled: true}

	pages := map[string]func(*options.Opts) ([]byte, error){
		"index":           templates.RenderIndex,
		"forgot-password": templates.RenderForgotPassword,
		"reset-password":  templates.RenderResetPassword,
	}

	for name, render := range pages {
		t.Run(name, func(t *testing.T) {
			page, err := render(opts)
			require.NoError(t, err)

			state := readFormSubmitState(t, page)

			assert.Equal(t, "post", state.method, "form must declare method=\"post\"")
			require.Equal(t, 1, state.submitButtons, "form must hold exactly one submit button")
			assert.True(t, state.submitDisabled, "submit button must be rendered disabled until the handler enables it")
			assert.True(t, state.submitNoRestore,
				"submit button must carry autocomplete=\"off\" so Firefox does not restore it enabled on reload")
			assert.True(t, state.hasNoscriptNote, "form must tell users without JavaScript that it needs JavaScript")
		})
	}
}
