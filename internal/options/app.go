// Package options handles application configuration and command-line flag parsing.
package options

import (
	"flag"
	"fmt"
	"io"
	"math"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	ldap "github.com/netresearch/simple-ldap-go"

	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/email"
)

// ResetIdentifierMode selects which identifier types the password reset form accepts.
type ResetIdentifierMode string

const (
	// ResetIdentifierEmail accepts only email addresses (default, backward compatible).
	ResetIdentifierEmail ResetIdentifierMode = "email"
	// ResetIdentifierUsername accepts only usernames (sAMAccountName / uid).
	ResetIdentifierUsername ResetIdentifierMode = "username"
	// ResetIdentifierBoth accepts either an email address or a username in one field.
	ResetIdentifierBoth ResetIdentifierMode = "both"
	// maxCfTurnstileTimeoutSeconds limits Turnstile verification to stay within the server write timeout.
	maxCfTurnstileTimeoutSeconds = 5
)

// Valid reports whether the mode is a recognized value.
func (m ResetIdentifierMode) Valid() bool {
	switch m {
	case ResetIdentifierEmail, ResetIdentifierUsername, ResetIdentifierBoth:
		return true
	default:
		return false
	}
}

// Opts holds application configuration from environment variables and command-line flags.
type Opts struct {
	Port             string
	LDAP             ldap.Config
	ReadonlyUser     string
	ReadonlyPassword string

	MinLength                  uint
	MinNumbers                 uint
	MinSymbols                 uint
	MinUppercase               uint
	MinLowercase               uint
	PasswordCanIncludeUsername bool

	// Password Reset Configuration
	PasswordResetEnabled         bool
	UnlockAccountOnPasswordReset bool
	ResetIdentifierMode          ResetIdentifierMode
	ResetTokenExpiryMinutes      uint
	ResetRateLimitRequests       uint
	ResetRateLimitWindowMinutes  uint
	SMTPHost                     string
	SMTPPort                     uint
	SMTPUsername                 string
	SMTPPassword                 string
	SMTPFromAddress              string
	AppBaseURL                   string

	SMTPFromName         string
	EmailReplyTo         string
	EmailTemplateHTML    string
	EmailTemplateText    string
	EmailTemplateSubject string
	SMTPHeaderOverrides  map[string]string

	// Branding customisation. The zero value reproduces the stock appearance.
	Branding Branding

	// Optional dedicated service account for password reset operations
	// If not set, falls back to ReadonlyUser for backward compatibility
	ResetUser     string
	ResetPassword string

	CfTurnstileEnabled bool
	CfTurnstileSiteKey string
	CfTurnstileSecret  string
	CfTurnstileTimeout time.Duration
}

// ConfigError represents a configuration validation error.
type ConfigError struct {
	Errors []string
}

func (e *ConfigError) Error() string {
	return "configuration errors: " + strings.Join(e.Errors, "; ")
}

// Add adds an error message to the ConfigError.
func (e *ConfigError) Add(msg string) {
	e.Errors = append(e.Errors, msg)
}

// HasErrors returns true if there are any errors.
func (e *ConfigError) HasErrors() bool {
	return len(e.Errors) > 0
}

func checkRequired(name string, value *string, missing *[]string) {
	if *value == "" {
		*missing = append(*missing, name)
	}
}

func envStringOrDefault(name, d string) string {
	if v, exists := os.LookupEnv(name); exists && v != "" {
		return v
	}

	return d
}

// envStringAllowEmpty is envStringOrDefault for variables where an explicitly
// empty value is a meaningful setting rather than "unset".
//
// BRANDING_PRODUCT_NAME needs this: clearing the wordmark to show a logo alone
// is a supported configuration, and the usual helper would silently restore
// the default. Container deployments have only environment variables, so
// falling back to the command-line flag is not an answer.
func envStringAllowEmpty(name, d string) string {
	if v, exists := os.LookupEnv(name); exists {
		return v
	}

	return d
}

func envIntOrDefault(name string, d uint64, errs *ConfigError) uint {
	raw := envStringOrDefault(name, strconv.FormatUint(d, 10))

	v, err := strconv.ParseUint(raw, 10, strconv.IntSize)
	if err != nil {
		errs.Add(fmt.Sprintf("invalid value for %s: %q is not a valid unsigned integer", name, raw))
		return uint(d) // Return default on error
	}

	return uint(v)
}

// Upper bounds for the numeric settings. They are parsed as uint but converted
// downstream — the SMTP port and the request count to int, the minute values to
// a time.Duration. strconv.ParseUint and flag.Uint both accept the full uint
// range, so without these bounds such a value would wrap silently into a
// negative int (a rate limiter that blocks everything) or a negative duration
// (a window that expires before it begins, a reset token that never expires).
const (
	// maxSMTPPort is the highest valid TCP port number.
	maxSMTPPort = 65535
	// maxDurationMinutes is the largest minute count that still fits into a
	// time.Duration, which counts nanoseconds in an int64: about 292 years.
	maxDurationMinutes = uint64(math.MaxInt64 / int64(time.Minute))
	// maxRateLimitRequests is the largest request count representable as an int.
	maxRateLimitRequests = uint64(math.MaxInt)
)

// checkUintMax records a config error when value exceeds max. name is the
// command-line flag the value came from.
func checkUintMax(name string, value uint, maxValue uint64, errs *ConfigError) {
	if uint64(value) > maxValue {
		errs.Add(fmt.Sprintf("invalid value for %s: %d exceeds the maximum of %d", name, value, maxValue))
	}
}

func envBoolOrDefault(name string, d bool, errs *ConfigError) bool {
	raw := envStringOrDefault(name, strconv.FormatBool(d))

	v, err := strconv.ParseBool(raw)
	if err != nil {
		errs.Add(fmt.Sprintf("invalid value for %s: %q is not a valid boolean", name, raw))
		return d // Return default on error
	}

	return v
}

const headerOverridePrefix = "SMTP_HEADER_OVERRIDE_"

// reservedHeaderOverride lists structural MIME headers that must not be
// overridden, keyed by canonical form.
var reservedHeaderOverride = map[string]bool{
	"Mime-Version":              true,
	"Content-Type":              true,
	"Content-Transfer-Encoding": true,
}

// parseHeaderOverrides scans environ for SMTP_HEADER_OVERRIDE_* entries and
// builds a header map (suffix "_" => "-"). Invalid names/values and reserved
// structural headers are reported into errs (fail-fast). The map key is the
// hyphenated header name; the email layer canonicalizes on use.
func parseHeaderOverrides(environ []string, errs *ConfigError) map[string]string {
	overrides := map[string]string{}
	for _, kv := range environ {
		name, value, found := strings.Cut(kv, "=")
		if !found {
			continue
		}
		if !strings.HasPrefix(name, headerOverridePrefix) {
			continue
		}
		suffix := name[len(headerOverridePrefix):]
		if suffix == "" {
			errs.Add(fmt.Sprintf("invalid %s: header name is empty", name))
			continue
		}
		headerName := strings.ReplaceAll(suffix, "_", "-")

		if err := email.ValidateHeaderName(headerName); err != nil {
			errs.Add(fmt.Sprintf("invalid %s: %v", name, err))
			continue
		}
		if err := email.ValidateHeaderValue(value); err != nil {
			errs.Add(fmt.Sprintf("invalid value for %s: %v", name, err))
			continue
		}
		if reservedHeaderOverride[textproto.CanonicalMIMEHeaderKey(headerName)] {
			errs.Add(name + ": cannot override structural MIME header")
			continue
		}
		overrides[headerName] = value
	}
	return overrides
}

// Parse parses command-line flags and environment variables into configuration options.
// It is a convenience wrapper around ParseArgs that reads os.Args[1:].
// Returns an error if required options are missing or values are invalid.
func Parse() (*Opts, error) {
	return ParseArgs(os.Args[1:])
}

// ParseArgs parses the given command-line arguments (without the program name)
// and environment variables into configuration options.
// Returns an error if required options are missing or values are invalid.
//
// Unlike Parse, this function does NOT read os.Args, so callers have full
// control over the argument list. This makes it safe to use under `go test`,
// where os.Args contains test-binary flags that would otherwise leak in.
func ParseArgs(args []string) (*Opts, error) {
	// Load .env files if they exist (native runs)
	// When running in Docker Compose, env vars are already injected via env_file
	//nolint:errcheck // .env files are optional in containerized environments
	_ = godotenv.Load(".env.local", ".env")

	// Collect all errors during parsing
	errs := &ConfigError{}

	// Use a custom FlagSet to allow multiple Parse() calls in tests
	fs := flag.NewFlagSet("gopherpass", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // Suppress flag parse error output; errors are collected in ConfigError

	var (
		fPort       = fs.String("port", envStringOrDefault("PORT", "3000"), "Port to listen on.")
		fLdapServer = fs.String(
			"ldap-server",
			envStringOrDefault("LDAP_SERVER", ""),
			"LDAP server URI, has to begin with `ldap://` or `ldaps://`. "+
				"If this is an ActiveDirectory server, this *has* to be `ldaps://`.",
		)
		fIsActiveDirectory = fs.Bool(
			"active-directory",
			envBoolOrDefault("LDAP_IS_AD", false, errs),
			"Mark the LDAP server as ActiveDirectory.",
		)
		fBaseDN       = fs.String("base-dn", envStringOrDefault("LDAP_BASE_DN", ""), "Base DN of your LDAP directory.")
		fReadonlyUser = fs.String(
			"readonly-user",
			envStringOrDefault("LDAP_READONLY_USER", ""),
			"User that can read all users in your LDAP directory.",
		)
		fReadonlyPassword = fs.String(
			"readonly-password",
			envStringOrDefault("LDAP_READONLY_PASSWORD", ""),
			"Password for the readonly user.",
		)

		fMinLength = fs.Uint(
			"min-length",
			envIntOrDefault("MIN_LENGTH", 8, errs),
			"Minimum length of the password.",
		)
		fMinNumbers = fs.Uint(
			"min-numbers",
			envIntOrDefault("MIN_NUMBERS", 1, errs),
			"Minimum amount of numbers in the password.",
		)
		fMinSymbols = fs.Uint(
			"min-symbols",
			envIntOrDefault("MIN_SYMBOLS", 1, errs),
			"Minimum amount of symbols in the password.",
		)
		fMinUppercase = fs.Uint(
			"min-uppercase",
			envIntOrDefault("MIN_UPPERCASE", 1, errs),
			"Minimum amount of uppercase letters in the password.",
		)
		fMinLowercase = fs.Uint(
			"min-lowercase",
			envIntOrDefault("MIN_LOWERCASE", 1, errs),
			"Minimum amount of lowercase letters in the password.",
		)
		fPasswordCanIncludeUsername = fs.Bool(
			"password-can-include-username",
			envBoolOrDefault("PASSWORD_CAN_INCLUDE_USERNAME", false, errs),
			"Enables that the password can include the username.",
		)

		// Password Reset flags
		fPasswordResetEnabled = fs.Bool(
			"password-reset-enabled",
			envBoolOrDefault("PASSWORD_RESET_ENABLED", false, errs),
			"Enable password reset feature.",
		)
		fUnlockAccountOnPasswordReset = fs.Bool(
			"unlock-account-on-password-reset",
			envBoolOrDefault("UNLOCK_ACCOUNT_ON_PASSWORD_RESET", false, errs),
			"Unlock Active Directory account after a successful password reset.",
		)
		fResetIdentifierMode = fs.String(
			"reset-identifier-mode",
			envStringOrDefault("RESET_IDENTIFIER_MODE", string(ResetIdentifierEmail)),
			"Which identifier the password reset form accepts: `email`, `username`, or `both`.",
		)
		fResetTokenExpiryMinutes = fs.Uint(
			"reset-token-expiry-minutes",
			envIntOrDefault("RESET_TOKEN_EXPIRY_MINUTES", 15, errs),
			"Token validity duration in minutes.",
		)
		fResetRateLimitRequests = fs.Uint(
			"reset-rate-limit-requests",
			envIntOrDefault("RESET_RATE_LIMIT_REQUESTS", 3, errs),
			"Max password reset requests per time window.",
		)
		fResetRateLimitWindowMinutes = fs.Uint(
			"reset-rate-limit-window-minutes",
			envIntOrDefault("RESET_RATE_LIMIT_WINDOW_MINUTES", 60, errs),
			"Rate limit time window in minutes.",
		)
		fSMTPHost = fs.String(
			"smtp-host",
			envStringOrDefault("SMTP_HOST", "smtp.gmail.com"),
			"SMTP server hostname.",
		)
		fSMTPPort     = fs.Uint("smtp-port", envIntOrDefault("SMTP_PORT", 587, errs), "SMTP server port.")
		fSMTPUsername = fs.String(
			"smtp-username",
			envStringOrDefault("SMTP_USERNAME", ""),
			"SMTP authentication username.",
		)
		fSMTPPassword = fs.String(
			"smtp-password",
			envStringOrDefault("SMTP_PASSWORD", ""),
			"SMTP authentication password.",
		)
		fSMTPFromAddress = fs.String(
			"smtp-from-address",
			envStringOrDefault("SMTP_FROM_ADDRESS", ""),
			"Email sender address.",
		)
		fAppBaseURL = fs.String(
			"app-base-url",
			envStringOrDefault("APP_BASE_URL", ""),
			"Base URL for password reset links (e.g., https://pwd.example.com).",
		)
		fSMTPFromName = fs.String(
			"smtp-from-name",
			envStringOrDefault("SMTP_FROM_NAME", ""),
			"Optional display name for the From header (e.g. \"ACME IT\").",
		)
		fEmailReplyTo = fs.String(
			"email-reply-to",
			envStringOrDefault("EMAIL_REPLY_TO", ""),
			"Optional Reply-To address for reset emails.",
		)
		fEmailTemplateHTML = fs.String(
			"email-template-html",
			envStringOrDefault("EMAIL_TEMPLATE_HTML", ""),
			"Path to a custom HTML email body template (Go template). Empty uses the built-in default.",
		)
		fEmailTemplateText = fs.String(
			"email-template-text",
			envStringOrDefault("EMAIL_TEMPLATE_TEXT", ""),
			"Path to a custom plain-text email body template (Go template). Empty uses the built-in default.",
		)
		fEmailTemplateSubject = fs.String(
			"email-template-subject",
			envStringOrDefault("EMAIL_TEMPLATE_SUBJECT", ""),
			"Subject line template (Go template). Empty uses \"Password Reset Request\".",
		)

		// Branding. Every value is optional; unset ones reproduce the stock
		// appearance, so an existing deployment looks unchanged after upgrade.
		fBrandingDir = fs.String(
			"branding-dir",
			envStringOrDefault("BRANDING_DIR", ""),
			"Directory whose files override the built-in static assets (logo, favicons, manifest). "+
				"Empty serves only the embedded assets.",
		)
		fBrandingProductName = fs.String(
			"branding-product-name",
			envStringAllowEmpty("BRANDING_PRODUCT_NAME", DefaultProductName),
			"Product name shown next to the logo. Empty hides the wordmark and then requires branding-logo-alt.",
		)
		fBrandingPageTitle = fs.String(
			"branding-page-title",
			envStringOrDefault("BRANDING_PAGE_TITLE", ""),
			"Browser tab title of the start page. The reset pages keep their own prefix and append "+
				"the product name. Empty derives this one from branding-product-name too.",
		)
		fBrandingLogoAlt = fs.String(
			"branding-logo-alt",
			envStringOrDefault("BRANDING_LOGO_ALT", ""),
			"Alternative text for the logo, used only when no wordmark is shown. While a wordmark is "+
				"rendered the logo stays decorative, because a screen reader would otherwise announce "+
				"the name twice.",
		)
		fBrandingShowAttribution = fs.Bool(
			"branding-show-attribution",
			envBoolOrDefault("BRANDING_SHOW_ATTRIBUTION", true, errs),
			"Show the \"Built by Netresearch\" footer line.",
		)

		// Optional dedicated service account for password reset (recommended for security)
		fResetUser = fs.String(
			"reset-user",
			envStringOrDefault("LDAP_RESET_USER", ""),
			"Optional dedicated user for password reset operations. "+
				"Falls back to readonly-user if not set.",
		)
		fResetPassword = fs.String(
			"reset-password",
			envStringOrDefault("LDAP_RESET_PASSWORD", ""),
			"Password for the dedicated reset user.",
		)

		fCfTurnstileEnabled = fs.Bool(
			"cf-turnstile-enabled",
			envBoolOrDefault("CF_TURNSTILE_ENABLED", false, errs),
			"Enable Cloudflare Turnstile bot protection.",
		)
		fCfTurnstileSiteKey = fs.String(
			"cf-turnstile-site-key",
			envStringOrDefault("CF_TURNSTILE_SITE_KEY", ""),
			"Cloudflare Turnstile site key.",
		)
		fCfTurnstileSecret = fs.String(
			"cf-turnstile-secret",
			envStringOrDefault("CF_TURNSTILE_SECRET", ""),
			"Cloudflare Turnstile secret key.",
		)
		fCfTurnstileTimeoutSeconds = fs.Uint(
			"cf-turnstile-timeout-seconds",
			envIntOrDefault("CF_TURNSTILE_TIMEOUT_SECONDS", 5, errs),
			"Timeout in seconds for Cloudflare Turnstile verification.",
		)
	)

	// Parse the provided command-line arguments (caller passes args without program name)
	if err := fs.Parse(args); err != nil {
		errs.Add(fmt.Sprintf("flag parsing error: %v", err))
	}

	validateCfTurnstileConfig(
		*fCfTurnstileEnabled,
		*fCfTurnstileSiteKey,
		*fCfTurnstileSecret,
		*fCfTurnstileTimeoutSeconds,
		errs,
	)

	// Keep the conversions at the use sites total: see the bound constants.
	checkUintMax("smtp-port", *fSMTPPort, maxSMTPPort, errs)
	checkUintMax("reset-token-expiry-minutes", *fResetTokenExpiryMinutes, maxDurationMinutes, errs)
	checkUintMax("reset-rate-limit-window-minutes", *fResetRateLimitWindowMinutes, maxDurationMinutes, errs)
	checkUintMax("reset-rate-limit-requests", *fResetRateLimitRequests, maxRateLimitRequests, errs)

	// Normalize and validate the password reset identifier mode
	resetIdentifierMode := ResetIdentifierMode(strings.ToLower(strings.TrimSpace(*fResetIdentifierMode)))
	if !resetIdentifierMode.Valid() {
		errs.Add(fmt.Sprintf(
			"invalid value for reset-identifier-mode: %q (expected email, username, or both)",
			*fResetIdentifierMode,
		))
	}

	if *fSMTPFromName != "" {
		if err := email.ValidateHeaderValue(*fSMTPFromName); err != nil {
			errs.Add(fmt.Sprintf("invalid value for SMTP_FROM_NAME: %v", err))
		}
	}

	// Address checks apply only when the reset feature is on: these values are
	// unused otherwise, and refusing to boot over a setting the deployment does
	// not exercise is a regression for anyone upgrading with a stale placeholder.
	//
	// They also use the permissive RFC parser rather than ValidateEmailAddress.
	// That regex demands a dotted TLD and so rejects noreply@localhost and
	// gopherpass@intranet — senders a local MTA delivers fine, and which booted
	// on every previous release. A malformed value is still caught; a merely
	// internal one is not treated as malformed.
	//
	// An EMPTY sender stays non-fatal for the same upgrade reason; main.go warns.
	if *fPasswordResetEnabled {
		if *fSMTPFromAddress != "" {
			if err := email.ValidateConfiguredAddress(*fSMTPFromAddress); err != nil {
				errs.Add(fmt.Sprintf("invalid value for SMTP_FROM_ADDRESS: %q is %v", *fSMTPFromAddress, err))
			}
		}
		if *fEmailReplyTo != "" {
			if err := email.ValidateConfiguredAddress(*fEmailReplyTo); err != nil {
				errs.Add(fmt.Sprintf("invalid value for EMAIL_REPLY_TO: %q is %v", *fEmailReplyTo, err))
			}
		}
	}

	if *fPasswordResetEnabled && *fUnlockAccountOnPasswordReset && !*fIsActiveDirectory {
		errs.Add("unlock-account-on-password-reset requires Active Directory")
	}

	headerOverrides := parseHeaderOverrides(os.Environ(), errs)

	branding := buildBranding(
		strings.TrimSpace(*fBrandingDir),
		strings.TrimSpace(*fBrandingProductName),
		strings.TrimSpace(*fBrandingPageTitle),
		strings.TrimSpace(*fBrandingLogoAlt),
		*fBrandingShowAttribution,
		errs,
	)

	// Collect all missing required options
	var missing []string
	checkRequired("ldap-server", fLdapServer, &missing)
	checkRequired("base-dn", fBaseDN, &missing)
	checkRequired("readonly-user", fReadonlyUser, &missing)
	checkRequired("readonly-password", fReadonlyPassword, &missing)

	// Add missing options to errors
	if len(missing) > 0 {
		errs.Add("required options missing: " + strings.Join(missing, ", "))
	}

	// Return error if any validation failed
	if errs.HasErrors() {
		return nil, errs
	}

	return &Opts{
		Port: *fPort,
		LDAP: ldap.Config{
			Server:            *fLdapServer,
			BaseDN:            *fBaseDN,
			IsActiveDirectory: *fIsActiveDirectory,
		},
		ReadonlyUser:     *fReadonlyUser,
		ReadonlyPassword: *fReadonlyPassword,

		MinLength:                  *fMinLength,
		MinNumbers:                 *fMinNumbers,
		MinSymbols:                 *fMinSymbols,
		MinUppercase:               *fMinUppercase,
		MinLowercase:               *fMinLowercase,
		PasswordCanIncludeUsername: *fPasswordCanIncludeUsername,

		PasswordResetEnabled:         *fPasswordResetEnabled,
		UnlockAccountOnPasswordReset: *fUnlockAccountOnPasswordReset,
		ResetIdentifierMode:          resetIdentifierMode,
		ResetTokenExpiryMinutes:      *fResetTokenExpiryMinutes,
		ResetRateLimitRequests:       *fResetRateLimitRequests,
		ResetRateLimitWindowMinutes:  *fResetRateLimitWindowMinutes,
		Branding:                     branding,
		SMTPHost:                     *fSMTPHost,
		SMTPPort:                     *fSMTPPort,
		SMTPUsername:                 *fSMTPUsername,
		SMTPPassword:                 *fSMTPPassword,
		SMTPFromAddress:              *fSMTPFromAddress,
		AppBaseURL:                   *fAppBaseURL,

		SMTPFromName:         *fSMTPFromName,
		EmailReplyTo:         *fEmailReplyTo,
		EmailTemplateHTML:    *fEmailTemplateHTML,
		EmailTemplateText:    *fEmailTemplateText,
		EmailTemplateSubject: *fEmailTemplateSubject,
		SMTPHeaderOverrides:  headerOverrides,

		ResetUser:     *fResetUser,
		ResetPassword: *fResetPassword,

		CfTurnstileEnabled: *fCfTurnstileEnabled,
		CfTurnstileSiteKey: *fCfTurnstileSiteKey,
		CfTurnstileSecret:  *fCfTurnstileSecret,
		CfTurnstileTimeout: cfTurnstileSecondsToDuration(*fCfTurnstileTimeoutSeconds),
	}, nil
}

// MustParse is like Parse but prints an error to stderr and exits with status 1 on failure.
// Use this in main() when you want the old behavior.
//
// Deprecated: Prefer Parse() and handle errors explicitly.
func MustParse() *Opts {
	opts, err := Parse()
	if err != nil {
		// Use standard library to avoid import cycle
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	return opts
}

// cfTurnstileSecondsToDuration converts the verification timeout into a
// duration. With Turnstile enabled, validateCfTurnstileConfig has rejected
// anything above maxCfTurnstileTimeoutSeconds and ParseArgs returns on errs
// before this runs, so the clamp is reachable only on the disabled path, where
// the resulting value is never read. It keeps the conversion total either way.
func cfTurnstileSecondsToDuration(seconds uint) time.Duration {
	if seconds > maxCfTurnstileTimeoutSeconds {
		return maxCfTurnstileTimeoutSeconds * time.Second
	}

	return time.Duration(seconds) * time.Second
}

func validateCfTurnstileConfig(
	enabled bool,
	siteKey, secret string,
	timeoutSeconds uint,
	errs *ConfigError,
) {
	// Every check below is scoped to the enabled case: with Turnstile off the
	// values are never read, so a leftover or zeroed setting must not keep the
	// application from starting.
	if !enabled {
		return
	}

	if siteKey == "" {
		errs.Add("cf-turnstile-site-key is required when cf-turnstile-enabled is true")
	}
	if secret == "" {
		errs.Add("cf-turnstile-secret is required when cf-turnstile-enabled is true")
	}
	if timeoutSeconds == 0 {
		errs.Add("cf-turnstile-timeout-seconds must be greater than zero")
	}
	checkUintMax("cf-turnstile-timeout-seconds", timeoutSeconds, maxCfTurnstileTimeoutSeconds, errs)
}
