// GopherPass LDAP Self-Service Password Changer provides a web interface
// for users to change and reset their LDAP passwords.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/static"

	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/csp"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/email"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/options"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/ratelimit"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/resettoken"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/rpchandler"
	webstatic "github.com/lufox-digital/ldap-selfservice-password-changer/internal/web/static"
	"github.com/lufox-digital/ldap-selfservice-password-changer/internal/web/templates"
)

const (
	healthCheckTimeout  = 3 * time.Second
	healthCheckEndpoint = "http://localhost:3000/health/live"

	defaultBodyLimit         = 4 * 1024
	defaultReadTimeout       = 10 * time.Second
	defaultWriteTimeout      = 10 * time.Second
	defaultIdleTimeout       = 120 * time.Second
	cleanupIntervalMinutes   = 5 * time.Minute
	staticCacheMaxAgeSeconds = 24 * 60 * 60
	// versionedAssetMaxAgeSeconds is one year, the conventional ceiling for
	// assets whose URL changes with their content.
	versionedAssetMaxAgeSeconds = 365 * 24 * 60 * 60
)

// healthCheckFlag is the CLI flag that triggers a standalone health-check run.
const healthCheckFlag = "--health-check"

// isHealthCheckInvocation returns true when the given args list asks for a
// standalone health-check run (used by the Docker HEALTHCHECK).
func isHealthCheckInvocation(args []string) bool {
	return len(args) == 2 && args[1] == healthCheckFlag
}

// isLDAPEncrypted reports whether the configured LDAP server URL uses ldaps://.
func isLDAPEncrypted(server string) bool {
	return strings.HasPrefix(server, "ldaps://")
}

// buildEmailConfig constructs an email.Config from application options.
// Extracted for testability.
func buildEmailConfig(opts *options.Opts) email.Config {
	// options.ParseArgs rejects a port above 65535, so this fits in an int.
	smtpPort := int(opts.SMTPPort) // #nosec G115 -- ParseArgs bounds this to maxSMTPPort
	return email.Config{
		SMTPHost:         opts.SMTPHost,
		SMTPPort:         smtpPort,
		SMTPUsername:     opts.SMTPUsername,
		SMTPPassword:     opts.SMTPPassword,
		FromAddress:      opts.SMTPFromAddress,
		FromName:         opts.SMTPFromName,
		ReplyTo:          opts.EmailReplyTo,
		BaseURL:          opts.AppBaseURL,
		ExpiryMinutes:    opts.ResetTokenExpiryMinutes,
		SubjectTemplate:  opts.EmailTemplateSubject,
		TemplateHTMLPath: opts.EmailTemplateHTML,
		TemplateTextPath: opts.EmailTemplateText,
		HeaderOverrides:  opts.SMTPHeaderOverrides,
	}
}

// resetRateLimitSettings extracts rate limiting settings safely from options.
// Returns request count and the window duration.
func resetRateLimitSettings(opts *options.Opts) (int, time.Duration) {
	// Both values are bounded by options.ParseArgs, so neither conversion wraps.
	resetRequests := int(opts.ResetRateLimitRequests) // #nosec G115 -- ParseArgs bounds this to math.MaxInt
	// #nosec G115 -- ParseArgs bounds this to maxDurationMinutes
	resetWindowDuration := time.Duration(opts.ResetRateLimitWindowMinutes) * time.Minute
	return resetRequests, resetWindowDuration
}

// newHandlerWithResetServices wires up all reset-related services and returns
// a fully configured Handler. Any LDAP connection error is propagated.
//
// Background cleanup goroutines are started only AFTER handler initialisation
// succeeds. This guarantees that a failed handler init leaks nothing — neither
// the token store's cleanup goroutine nor the IP limiter's.
func newHandlerWithResetServices(opts *options.Opts) (*rpchandler.Handler, error) {
	// Initialize token store (cleanup started below, only on success).
	tokenStore := resettoken.NewStore()

	// Initialize email service (fails fast on bad templates/config).
	emailConfig := buildEmailConfig(opts)
	emailService, err := email.NewService(&emailConfig)
	if err != nil {
		return nil, fmt.Errorf("initialize email service: %w", err)
	}

	// Initialize email-based rate limiter (per-user protection)
	resetRequests, resetWindowDuration := resetRateLimitSettings(opts)
	rateLimiter := ratelimit.NewLimiter(resetRequests, resetWindowDuration)

	// Initialize IP-based rate limiter (cleanup started below, only on success).
	ipLimiter := ratelimit.NewIPLimiter()

	h, err := rpchandler.NewWithServices(opts, tokenStore, emailService, rateLimiter, ipLimiter)
	if err != nil {
		// Handler init failed — do NOT start background goroutines.
		return nil, fmt.Errorf("build handler with reset services: %w", err)
	}

	// Success: start background cleanup goroutines now that ownership of the
	// handler (and its dependencies) is being transferred to the caller.
	tokenStore.StartCleanup(cleanupIntervalMinutes)
	ipLimiter.StartCleanup(cleanupIntervalMinutes)

	return h, nil
}

// newHandlerWithoutResetServices creates a Handler without password reset
// services but still attaches an IP rate limiter for change-password.
//
// The IP limiter's cleanup goroutine is started only AFTER rpchandler.New
// succeeds so that a failed handler init does not leak a goroutine.
func newHandlerWithoutResetServices(opts *options.Opts) (*rpchandler.Handler, error) {
	baseHandler, err := rpchandler.New(opts)
	if err != nil {
		return nil, fmt.Errorf("build base handler: %w", err)
	}

	// Handler init succeeded — now safe to create the IP limiter and start
	// its background cleanup goroutine.
	ipLimiter := ratelimit.NewIPLimiter()
	ipLimiter.StartCleanup(cleanupIntervalMinutes)
	baseHandler.SetIPLimiter(ipLimiter)
	return baseHandler, nil
}

// emptySenderDetail explains why an unset SMTP_FROM_ADDRESS breaks delivery.
const emptySenderDetail = "SMTP_FROM_ADDRESS is not set; password reset emails will be sent " +
	"with an empty sender and are likely to be rejected by the receiving MTA"

// droppedFromNameDetail is appended when SMTP_FROM_NAME is set as well. Each
// value passes its own startup check, so the combination looks configured while
// the display name cannot be used: see formatFrom in internal/email/headers.go.
const droppedFromNameDetail = "; SMTP_FROM_NAME is set but will be dropped, because a display " +
	"name without an address cannot form a valid From header — set SMTP_FROM_ADDRESS to use it"

// warnEmptySender logs the startup warning for a reset-enabled deployment with
// no sender address. It is not fatal: an empty sender was accepted before the
// email-template feature, so refusing to boot would break existing deployments.
// It is still broken in practice — an empty sender means MAIL FROM:<> (the null
// sender, reserved for bounces) and a From: header with no address.
func warnEmptySender(fromName string) {
	detail := emptySenderDetail
	if fromName != "" {
		detail += droppedFromNameDetail
	}
	slog.Warn("smtp_from_address_empty", "detail", detail, "from_name_dropped", fromName != "")
}

// buildRPCHandler selects the appropriate handler factory based on whether
// the password reset feature is enabled.
func buildRPCHandler(opts *options.Opts) (*rpchandler.Handler, error) {
	if opts.PasswordResetEnabled {
		slog.Info("password reset feature enabled")
		if opts.SMTPFromAddress == "" {
			warnEmptySender(opts.SMTPFromName)
		}
		return newHandlerWithResetServices(opts)
	}
	return newHandlerWithoutResetServices(opts)
}

// logLDAPSecurityStatus logs information about the LDAP connection
// encryption status and emits a warning for cleartext configurations.
func logLDAPSecurityStatus(opts *options.Opts) {
	encrypted := isLDAPEncrypted(opts.LDAP.Server)
	slog.Info("ldap_connection_configuration",
		"server", opts.LDAP.Server,
		"encrypted", encrypted,
	)
	if !encrypted {
		slog.Warn("ldap_connection_not_encrypted",
			"server", opts.LDAP.Server,
			"risk", "passwords transmitted in cleartext over network",
			"recommendation", "use ldaps:// for production deployments to encrypt credentials in transit",
		)
	}
}

// buildApp builds a Fiber app with middleware preconfigured for this service.
// Routes are not registered here; use registerCorePages (and optionally
// registerResetPages when the reset feature is enabled) for that.
//
// The whole Opts is taken rather than just the branding directory so that the
// only production call site cannot drift from what the tests exercise: a
// change that stopped forwarding the configured directory would have to happen
// inside this function, where TestBuildApp_BrandingOverlayIsServed sees it.
func buildApp(opts *options.Opts) (*fiber.App, error) {
	app := fiber.New(fiber.Config{
		AppName:      "netresearch/ldap-selfservice-password-changer",
		BodyLimit:    defaultBodyLimit,
		ReadTimeout:  defaultReadTimeout,  // Maximum time to read request (prevents slowloris)
		WriteTimeout: defaultWriteTimeout, // Maximum time to write response
		IdleTimeout:  defaultIdleTimeout,  // Maximum time to keep idle connections alive
	})

	app.Use(compress.New(compress.Config{
		Level: compress.LevelBestSpeed,
	}))

	// Security headers middleware
	app.Use(helmet.New(helmet.Config{
		ContentSecurityPolicy: csp.Build(opts.CfTurnstileEnabled),
		XFrameOptions:         "DENY",
		ContentTypeNosniff:    "nosniff",
		ReferrerPolicy:        "strict-origin-when-cross-origin",
		PermissionPolicy:      "geolocation=(), microphone=(), camera=()",
	}))

	assets, err := webstatic.NewOverlay(opts.Branding.Dir)
	if err != nil {
		return nil, fmt.Errorf("branding assets: %w", err)
	}

	// Scripts and stylesheets are referenced through webstatic.AssetPath, so
	// their URL changes with their content and a cached copy cannot outlive a
	// deploy. Any version is answered with the current files: during a rolling
	// deploy a page from one build can request its assets from another, and a
	// 404 there would leave the submit button disabled. Only the running
	// build's version is marked immutable. This holds between builds that both
	// have this route; see docs/api-reference.md for the first rollout.
	app.Get(webstatic.VersionedPrefix+":version/*", static.New("", static.Config{
		FS:             assets,
		Next:           notVersionedAsset,
		ModifyResponse: versionedCacheControl,
	}))

	app.Use("/static", static.New("", static.Config{
		FS:     assets,
		MaxAge: staticCacheMaxAgeSeconds,
	}))

	return app, nil
}

// notVersionedAsset skips the versioned route for files the version does not
// cover, such as the logos a branding directory may replace.
func notVersionedAsset(c fiber.Ctx) bool {
	return !webstatic.IsVersioned(c.Params("*"))
}

// versionedCacheControl marks an asset requested under the running build's
// version as immutable for a year. An asset requested under another version
// gets the current file, which may differ from what that version named, so it
// must not be cached.
func versionedCacheControl(c fiber.Ctx) error {
	status := c.Response().StatusCode()
	if status < fiber.StatusOK || status >= fiber.StatusBadRequest {
		return nil
	}
	if c.Params("version") == webstatic.AssetVersion() {
		c.Set(fiber.HeaderCacheControl, fmt.Sprintf("public, max-age=%d, immutable", versionedAssetMaxAgeSeconds))
	} else {
		c.Set(fiber.HeaderCacheControl, "no-cache")
	}
	return nil
}

// rpcHandleFunc is the minimal surface of *rpchandler.Handler used by
// registerCorePages; accepting a function makes the function testable without
// a fully wired Handler (which requires an LDAP connection).
type rpcHandleFunc = fiber.Handler

// registerCorePages registers the main routes that are always available: the
// index page, the RPC endpoint and the health check.
func registerCorePages(app *fiber.App, index []byte, rpcHandle rpcHandleFunc) {
	app.Get("/", func(c fiber.Ctx) error {
		c.Set("Content-Type", fiber.MIMETextHTMLCharsetUTF8)
		return c.Send(index)
	})

	app.Post("/api/rpc", rpcHandle)

	app.Get("/health/live", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "alive"})
	})
}

// registerResetPages registers the password reset pages when the feature is
// enabled. Returns any template rendering errors.
func registerResetPages(app *fiber.App, opts *options.Opts) error {
	forgotPasswordPage, err := templates.RenderForgotPassword(opts)
	if err != nil {
		return fmt.Errorf("render forgot-password page: %w", err)
	}
	resetPasswordPage, err := templates.RenderResetPassword(opts)
	if err != nil {
		return fmt.Errorf("render reset-password page: %w", err)
	}

	app.Get("/forgot-password", func(c fiber.Ctx) error {
		c.Set("Content-Type", fiber.MIMETextHTMLCharsetUTF8)
		return c.Send(forgotPasswordPage)
	})

	app.Get("/reset-password", func(c fiber.Ctx) error {
		c.Set("Content-Type", fiber.MIMETextHTMLCharsetUTF8)
		return c.Send(resetPasswordPage)
	})

	return nil
}

// buildServer orchestrates all the pieces needed to produce a ready-to-listen
// Fiber app, returning an error instead of exiting the process.
func buildServer(opts *options.Opts) (*fiber.App, error) {
	logLDAPSecurityStatus(opts)

	rpcHandler, err := buildRPCHandler(opts)
	if err != nil {
		return nil, err
	}

	index, err := templates.RenderIndex(opts)
	if err != nil {
		return nil, fmt.Errorf("render index page: %w", err)
	}

	app, err := buildApp(opts)
	if err != nil {
		return nil, err
	}

	registerCorePages(app, index, rpcHandler.Handle)

	if opts.PasswordResetEnabled {
		if err := registerResetPages(app, opts); err != nil {
			return nil, fmt.Errorf("register reset pages: %w", err)
		}
	}

	return app, nil
}

// Build-injected version metadata. Populated by release.yml's ldflags:
//
//	-X main.version=<tag>
//	-X main.build=<commit-sha>
//	-X main.buildTime=<commit-timestamp>
//
// `version` defaults to "dev" so local `go run .` / `go build` logs
// something meaningful; `build` and `buildTime` default to empty and
// are kept as declared receivers so the fleet-uniform ldflag string
// always has a target (no risk of unknown-symbol linker strictness).
// Logged on startup so operators can confirm which artifact is live.
var (
	version   = "dev"
	build     = ""
	buildTime = ""
)

// healthCheckFunc is the indirection used by run() to invoke the health check.
// Tests override this to assert that the --health-check branch is actually
// taken and to control the outcome deterministically. Production code uses
// the default value, which calls runHealthCheck.
var healthCheckFunc = runHealthCheck

// buildServerFunc and shutdownContextFunc are indirections used by run() so the
// listen/graceful-shutdown path can be exercised without a real LDAP backend or
// process signals. Production uses the defaults; tests override them (see the
// healthCheckFunc pattern above).
var (
	buildServerFunc     = buildServer
	shutdownContextFunc = func() (context.Context, context.CancelFunc) {
		return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	}
)

// run is the testable entry point. It returns an exit code so main() only
// needs to call os.Exit. run never calls os.Exit itself.
//
// args is the full argv slice, including the program name at index 0, so that
// isHealthCheckInvocation can inspect args[1]. The remainder (args[1:]) is
// threaded into options.ParseArgs so that run() fully honors the args
// parameter and never falls back to os.Args.
func run(args []string) int {
	if isHealthCheckInvocation(args) {
		return healthCheckFunc()
	}

	// Forward args[1:] so tests can drive run() without os.Args interference.
	var flagArgs []string
	if len(args) > 1 {
		flagArgs = args[1:]
	}
	opts, err := options.ParseArgs(flagArgs)
	if err != nil {
		slog.Error("configuration error", "error", err)
		return 1
	}

	if !opts.CfTurnstileEnabled &&
		(opts.CfTurnstileSiteKey != "" || opts.CfTurnstileSecret != "") {
		slog.Warn(
			"turnstile_keys_configured_but_disabled",
			"detail",
			"Cloudflare Turnstile keys are configured but CF_TURNSTILE_ENABLED is false",
		)
	}

	app, err := buildServerFunc(opts)
	if err != nil {
		slog.Error("initialization failed", "error", err)
		return 1
	}

	// Shut down gracefully on SIGINT/SIGTERM so in-flight requests (e.g.
	// password resets) complete before the container stops.
	ctx, stop := shutdownContextFunc()
	defer stop()

	slog.Info("starting server", "port", opts.Port, "version", version, "build", build, "build_time", buildTime)
	if err := app.Listen(":"+opts.Port, fiber.ListenConfig{
		GracefulContext: ctx,
		ShutdownTimeout: 10 * time.Second,
	}); err != nil {
		slog.Error("failed to start web server", "error", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args))
}

// runHealthCheck performs an HTTP health check against the running application
// using the default Docker HEALTHCHECK endpoint and timeout.
// Returns 0 if healthy (HTTP 200), 1 otherwise.
// Used by Docker HEALTHCHECK to verify the application is running correctly.
func runHealthCheck() int {
	return runHealthCheckAt(healthCheckEndpoint, healthCheckTimeout)
}

// runHealthCheckAt performs an HTTP health check against an arbitrary endpoint
// with a caller-supplied timeout. Returns 0 on HTTP 200, 1 otherwise.
// Extracted so tests can exercise the real code path against an httptest server.
func runHealthCheckAt(endpoint string, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return 1
	}

	client := &http.Client{}
	// G704: endpoint is either the compile-time constant healthCheckEndpoint
	// (via runHealthCheck) or test-controlled (via runHealthCheckAt), never
	// user-supplied.
	resp, err := client.Do(req) //nolint:gosec,nolintlint
	if err != nil {
		return 1
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusOK {
		return 0
	}

	return 1
}
