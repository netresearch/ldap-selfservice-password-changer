// Package templates provides HTML template rendering for web pages.
package templates

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"io/fs"

	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/options"
	webstatic "github.com/lufox-digital/ldap-selfservice-password-changer/internal/web/static"
)

//go:embed index.html
var rawIndex string

//go:embed forgot-password.html
var rawForgotPassword string

//go:embed reset-password.html
var rawResetPassword string

//go:embed atoms/button-primary.html
var rawButtonPrimary string

//go:embed atoms/button-secondary.html
var rawButtonSecondary string

//go:embed atoms/link.html
var rawLink string

//go:embed atoms/button-toggle.html
var rawButtonToggle string

//go:embed atoms/icons.html
var rawIcons string

//go:embed molecules/input-field.html
var rawInputField string

//go:embed molecules/theme-init-script.html
var rawThemeInitScript string

//go:embed molecules/density-init-script.html
var rawDensityInitScript string

//go:embed molecules/html-head.html
var rawHTMLHead string

//go:embed molecules/page-header.html
var rawPageHeader string

//go:embed molecules/page-footer.html
var rawPageFooter string

//go:embed molecules/toggle-buttons.html
var rawToggleButtons string

//go:embed molecules/form-submit.html
var rawFormSubmit string

//go:embed molecules/success-message.html
var rawSuccessMessage string

//go:embed molecules/page-title.html
var rawPageTitle string

//go:embed molecules/turnstile.html
var rawTurnstile string

//go:embed molecules/noscript-notice.html
var rawNoscriptNotice string

// HTML input types accepted by MakeInputOpts.
const (
	inputTypePassword = "password"
	inputTypeText     = "text"
	inputTypeEmail    = "email"
)

// optsKey is the template data key exposing configuration options.
const optsKey = "opts"

// brandingKey is the template data key exposing the branding configuration.
// The header, footer and page title templates are invoked with this value
// directly rather than the whole data map, so they stay usable in isolation.
const brandingKey = "branding"

// InputOpts holds configuration for rendering HTML input fields with validation and accessibility attributes.
type InputOpts struct {
	Name         string
	Placeholder  string
	Type         string
	Autocomplete string
	Help         string
}

// MakeInputOpts creates an InputOpts configuration for rendering form input fields.
func MakeInputOpts(name, placeholder, inputType, autocomplete, help string) InputOpts {
	if inputType != inputTypePassword && inputType != inputTypeText && inputType != inputTypeEmail {
		panic("InputOpts type must be one of `password`, `text`, or `email`")
	}

	return InputOpts{
		name,
		placeholder,
		inputType,
		autocomplete,
		help,
	}
}

func makeSlice(args ...any) []any {
	return args
}

// parseCommonTemplates parses all shared atom and molecule templates.
func parseCommonTemplates(tpl *template.Template) error {
	tpl.Funcs(templateFuncs())

	templates := []string{
		rawIcons,
		rawButtonPrimary,
		rawButtonSecondary,
		rawLink,
		rawButtonToggle,
		rawInputField,
		rawThemeInitScript,
		rawDensityInitScript,
		rawHTMLHead,
		rawPageHeader,
		rawPageFooter,
		rawToggleButtons,
		rawFormSubmit,
		rawSuccessMessage,
		rawPageTitle,
		rawTurnstile,
		rawNoscriptNotice,
	}

	for _, tmpl := range templates {
		if _, err := tpl.Parse(tmpl); err != nil {
			return fmt.Errorf("failed to parse common template: %w", err)
		}
	}

	return nil
}

// brandingFor returns the branding to render with.
//
// An Opts assembled by hand rather than by options.ParseArgs carries a zero
// Branding, which would render an empty <title> and an unnamed logo. Falling
// back to the stock configuration keeps such a caller from producing a broken
// page. NewBranding always derives a non-empty PageTitle, so an empty one is a
// reliable marker that the value never went through it.
func brandingFor(opts *options.Opts) options.Branding {
	if opts.Branding.PageTitle == "" {
		return options.DefaultBranding()
	}

	return opts.Branding
}

// templateFuncs returns the functions every template may call. asset maps an
// embedded script or stylesheet to its versioned URL.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"InputOpts": MakeInputOpts,
		"slice":     makeSlice,
		"asset":     assetURL,
	}
}

// assetURL returns the versioned URL of an embedded script or stylesheet. It
// fails for a name that is not embedded or not covered by the version, so a
// typo in a template stops rendering at startup instead of producing a URL
// that answers 404.
func assetURL(name string) (string, error) {
	if !webstatic.IsVersioned(name) {
		return "", fmt.Errorf("asset %q is not a versioned script or stylesheet", name)
	}
	if _, err := fs.Stat(webstatic.Static, name); err != nil {
		return "", fmt.Errorf("asset %q: %w", name, err)
	}
	return webstatic.AssetPath(name), nil
}

// renderTemplate renders a template with common setup logic.
func renderTemplate(templateName, rawTemplate string, data any) ([]byte, error) {
	// Parse dependencies first, BEFORE parsing main template
	tpl := template.New(templateName)

	// Parse common atom and molecule templates
	if err := parseCommonTemplates(tpl); err != nil {
		return nil, err
	}

	// NOW parse the main template after all dependencies are defined
	if _, err := tpl.Parse(rawTemplate); err != nil {
		return nil, fmt.Errorf("failed to parse %s template: %w", templateName, err)
	}

	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, templateName, data); err != nil {
		return nil, fmt.Errorf("failed to execute %s template: %w", templateName, err)
	}

	return buf.Bytes(), nil
}

// RenderIndex renders the main password change page with the provided configuration options.
func RenderIndex(opts *options.Opts) ([]byte, error) {
	data := map[string]any{
		optsKey:     opts,
		brandingKey: brandingFor(opts),
	}
	return renderTemplate("index", rawIndex, data)
}

// RenderForgotPassword renders the password reset request page with the provided configuration options.
func RenderForgotPassword(opts *options.Opts) ([]byte, error) {
	data := map[string]any{
		optsKey:     opts,
		brandingKey: brandingFor(opts),
	}
	return renderTemplate("forgot-password", rawForgotPassword, data)
}

// RenderResetPassword renders the password reset completion page with the provided configuration options.
func RenderResetPassword(opts *options.Opts) ([]byte, error) {
	data := map[string]any{
		optsKey:     opts,
		brandingKey: brandingFor(opts),
	}
	return renderTemplate("reset-password", rawResetPassword, data)
}
