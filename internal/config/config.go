// Package config loads, defaults and validates the joghd configuration.
//
// Values are layered: struct defaults first, then the TOML file, then
// JOGHD_-prefixed environment variables, with "__" separating structural
// levels. Everything is validated at startup so a misconfigured run fails
// immediately instead of silently monitoring nothing.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"

	// Report time zones are IANA names. Embedding the database lets them
	// load on a host without one, such as Windows or a scratch container.
	_ "time/tzdata"

	"github.com/knadh/koanf/parsers/toml"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/providers/structs"
	"github.com/knadh/koanf/v2"
	gomail "github.com/wneessen/go-mail"
	"go.uber.org/fx"

	"github.com/rahacloud/joghd/internal/alerter"
	"github.com/rahacloud/joghd/internal/cron"
	"github.com/rahacloud/joghd/internal/domain"
	"github.com/rahacloud/joghd/internal/logger"
	"github.com/rahacloud/joghd/internal/proxy"
)

// EnvPrefix is stripped from environment variable names before they are
// mapped onto configuration keys, e.g. JOGHD_APP__MODE -> app.mode.
const EnvPrefix = "JOGHD_"

// Run modes accepted by app.mode.
const (
	ModeOneshot    = "oneshot"
	ModeContinuous = "continuous"
)

// Defaults applied to values the operator left unset.
const (
	DefaultConcurrency        = 10
	DefaultReminderMultiplier = 6
	DefaultHTTPTimeout        = 10 * time.Second
	DefaultUserAgent          = "Joghd/1.0"
	DefaultLogLevel           = "info"

	DefaultTargetMethod   = http.MethodGet
	DefaultTargetInterval = 30 * time.Second
	DefaultExpectedStatus = http.StatusOK
	DefaultAlerterTimeout = 10 * time.Second

	DefaultHeartbeatMethod   = http.MethodGet
	DefaultHeartbeatInterval = time.Minute

	// DefaultSMTPAuth lets the SMTP client pick the strongest mechanism the
	// server offers.
	DefaultSMTPAuth = "auto"

	DefaultReportInclude = domain.ReportIncludeSummary
)

// AlertFanoutTimeout bounds how long a single alert fan-out may take. It is a
// safety net on top of the per-alerter timeouts: without it one wedged alerter
// could stall health checking indefinitely.
const AlertFanoutTimeout = 30 * time.Second

// CLIParams holds command-line parameters supplied before fx starts.
type CLIParams struct {
	ConfigPath string
	Mode       string

	// LogFile is added to log.output; LogFormat overrides log.format.
	LogFile   string
	LogFormat string
}

// Config holds all application configuration.
type Config struct {
	App       AppConfig                `koanf:"app"`
	Log       LogConfig                `koanf:"log"`
	HTTP      HTTPConfig               `koanf:"http"`
	Retry     RetryConfig              `koanf:"retry"`
	Metrics   MetricsConfig            `koanf:"metrics"`
	Heartbeat HeartbeatConfig          `koanf:"heartbeat"`
	Alerters  map[string]AlerterConfig `koanf:"alerters"`
	Targets   []domain.Target          `koanf:"targets"`
	Reports   []ReportConfig           `koanf:"reports"`
}

// Sections exposes the loaded configuration sections as individual fx
// dependencies. Keeping fx.Out off Config itself leaves Config usable as a
// plain koanf unmarshal target and defaults source.
type Sections struct {
	fx.Out

	App       AppConfig
	Log       LogConfig
	HTTP      HTTPConfig
	Retry     RetryConfig
	Metrics   MetricsConfig
	Heartbeat HeartbeatConfig
	Alerters  map[string]AlerterConfig
	Targets   []domain.Target
	Reports   []ReportConfig
}

// AlerterType identifies the concrete alerter implementation to build.
type AlerterType string

const (
	AlerterTypeTelegram   AlerterType = "telegram"
	AlerterTypeMattermost AlerterType = "mattermost"
	AlerterTypeSMTP       AlerterType = "smtp"
)

// AppConfig holds application-level settings.
type AppConfig struct {
	Mode string `koanf:"mode"`

	// LogLevel is the deprecated spelling of log.level, kept for one
	// release. log.level wins when both are set.
	LogLevel string `koanf:"log_level"`

	Concurrency        int `koanf:"concurrency"`
	ReminderMultiplier int `koanf:"reminder_multiplier"`
}

// LogConfig holds the log settings.
type LogConfig struct {
	// Level is debug, info, warn or error. Empty takes app.log_level, then
	// the default.
	Level string `koanf:"level"`

	// Format is text or json.
	Format string `koanf:"format"`

	// Output lists where every record goes: "stderr", "stdout" or a file
	// path. A file is opened in append mode and created if missing.
	Output []string `koanf:"output"`
}

// HTTPConfig holds HTTP client settings.
type HTTPConfig struct {
	Timeout             time.Duration `koanf:"timeout"`
	UserAgent           string        `koanf:"user_agent"`
	SkipTLSVerification bool          `koanf:"skip_tls_verification"`

	// Proxy is the default proxy for every target and alerter that does not
	// set its own: a proxy URL (http, https, socks5, socks5h), the literal
	// "direct", or empty to follow the HTTP_PROXY/HTTPS_PROXY environment.
	Proxy string `koanf:"proxy"`

	// CertExpiryWarning fails an https check whose certificate expires within
	// this window. Zero (the default) turns the check off; a target can set
	// its own window.
	CertExpiryWarning time.Duration `koanf:"cert_expiry_warning"`
}

// RetryConfig holds retry behavior settings.
type RetryConfig struct {
	MaxAttempts int           `koanf:"max_attempts"`
	InitialWait time.Duration `koanf:"initial_wait"`
	MaxWait     time.Duration `koanf:"max_wait"`
	Multiplier  float64       `koanf:"multiplier"`
}

// MetricsConfig holds the Prometheus metrics endpoint settings.
type MetricsConfig struct {
	// Listen is the host:port that serves /metrics, e.g. "127.0.0.1:9469".
	// Empty (the default) serves nothing.
	Listen string `koanf:"listen"`
}

// HeartbeatConfig holds the heartbeat to an external dead man's switch, such
// as healthchecks.io, which raises the alarm when the calls stop.
type HeartbeatConfig struct {
	// URL is called on every heartbeat. Empty (the default) turns the
	// heartbeat off.
	URL string `koanf:"url"`

	// Interval is the time between two heartbeats in continuous mode.
	Interval time.Duration `koanf:"interval"`

	// Method is the HTTP method of the call: GET, HEAD or POST.
	Method string `koanf:"method"`

	// Proxy routes the call, with the same values as http.proxy. Empty
	// inherits http.proxy.
	Proxy string `koanf:"proxy"`

	// Timeout bounds one call. Zero inherits http.timeout.
	Timeout time.Duration `koanf:"timeout"`

	// FailSuffix appends "/fail" to the URL path of the oneshot heartbeat
	// when a target failed, the healthchecks.io way to report a failure.
	FailSuffix bool `koanf:"fail_suffix"`
}

// heartbeatMethods are the accepted heartbeat.method values.
var heartbeatMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost}

// AlerterConfig holds a single alerter instance configuration. The
// enclosing map key acts as the instance name (e.g. "rahacloud"). Only
// the fields relevant to the chosen Type need to be set.
type AlerterConfig struct {
	Type      AlerterType   `koanf:"type"`
	Enabled   bool          `koanf:"enabled"`
	Companies []string      `koanf:"companies"`
	Timeout   time.Duration `koanf:"timeout"`

	// Kinds lists the kinds of notification the alerter receives: failure,
	// reminder, recovery and report. Empty receives every kind.
	Kinds []domain.Kind `koanf:"kinds"`

	// Proxy routes this alerter's requests through a proxy, with the same
	// values as http.proxy. Empty inherits http.proxy.
	Proxy string `koanf:"proxy"`

	// Telegram fields.
	BotToken string `koanf:"bot_token"`
	ChatID   string `koanf:"chat_id"`

	// Mattermost fields. Channel/Username/IconURL override the webhook
	// defaults and are all optional.
	WebhookURL string `koanf:"webhook_url"`
	Channel    string `koanf:"channel"`
	IconURL    string `koanf:"icon_url"`

	// Username is the display name of a mattermost alerter and the login of
	// an smtp alerter.
	Username string `koanf:"username"`

	// SMTP fields. Port defaults to the port of TLS, TLS to "starttls", and
	// Auth to "auto" when Username is set; without a Username nothing
	// authenticates.
	Host     string   `koanf:"host"`
	Port     int      `koanf:"port"`
	TLS      string   `koanf:"tls"`
	Auth     string   `koanf:"auth"`
	Password string   `koanf:"password"`
	From     string   `koanf:"from"`
	To       []string `koanf:"to"`
}

// ReportConfig holds one scheduled report, a [[reports]] entry.
type ReportConfig struct {
	Name string `koanf:"name"`

	// Schedule is a five-field cron expression, evaluated in TimeZone.
	Schedule string `koanf:"schedule"`

	// TimeZone is an IANA zone name such as "Europe/Madrid". Empty is the
	// host's local zone.
	TimeZone string `koanf:"time_zone"`

	Include domain.ReportInclude `koanf:"include"`

	// Alerters names the alerters that receive the report. Empty is every
	// enabled alerter.
	Alerters []string `koanf:"alerters"`
}

// Location returns the zone the report's schedule is evaluated in.
func (r ReportConfig) Location() (*time.Location, error) {
	// time.LoadLocation reads "" as UTC, not as the local zone.
	if r.TimeZone == "" {
		return time.Local, nil
	}

	loc, err := time.LoadLocation(r.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("unknown time zone %q: %w", r.TimeZone, err)
	}

	return loc, nil
}

// Receives tells whether the alerter takes notifications of the given kind;
// an empty kinds list takes every kind.
func (a AlerterConfig) Receives(kind domain.Kind) bool {
	return len(a.Kinds) == 0 || slices.Contains(a.Kinds, kind)
}

// Receivers returns the sorted names of the enabled alerters that receive the
// report: those it lists, or every enabled alerter when it lists none, as long
// as their kinds take reports.
func (r ReportConfig) Receivers(alerters map[string]AlerterConfig) []string {
	var names []string

	for name, a := range alerters {
		if a.Enabled && a.Receives(domain.KindReport) && (len(r.Alerters) == 0 || slices.Contains(r.Alerters, name)) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

// ReportsFor returns the names of the reports the named alerter receives:
// those that list it, and those that list no alerter at all.
func ReportsFor(alerter string, reports []ReportConfig) []string {
	var names []string

	for _, r := range reports {
		if len(r.Alerters) == 0 || slices.Contains(r.Alerters, alerter) {
			names = append(names, r.Name)
		}
	}

	return names
}

// Load loads configuration from file and environment variables.
func Load(configPath string) (*Config, error) {
	k := koanf.New(".")

	// Load defaults from struct
	if err := k.Load(structs.Provider(Default(), "koanf"), nil); err != nil {
		return nil, fmt.Errorf("loading defaults: %w", err)
	}

	// Load from TOML file if path is provided
	if configPath != "" {
		if err := k.Load(file.Provider(configPath), toml.Parser()); err != nil {
			return nil, fmt.Errorf("loading config file: %w", err)
		}
	}

	// Load from environment variables (JOGHD_ prefix). The provider hands
	// TransformFunc the raw variable name, so the prefix has to be stripped
	// here or every key lands under "joghd_..." and overrides nothing.
	if err := k.Load(env.Provider(".", env.Opt{
		Prefix: EnvPrefix,
		TransformFunc: func(key, value string) (string, any) {
			key = strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(key, EnvPrefix)), "__", ".")

			// A variable holds one string, so a list is written
			// comma-separated, e.g. JOGHD_LOG__OUTPUT=stdout,/var/log/joghd.log
			// or JOGHD_ALERTERS__A__KINDS=failure,report. Spaces around a
			// comma are dropped, so "stdout, stderr" does not open a file
			// named " stderr".
			if key == "log.output" || strings.HasSuffix(key, ".kinds") {
				return key, splitList(value)
			}

			return key, value
		},
	}), nil); err != nil {
		return nil, fmt.Errorf("loading env config: %w", err)
	}

	cfg, err := decodeSections(&loader{k: k})
	if err != nil {
		return nil, err
	}

	// Defaults are applied before validation so that validation sees the
	// values the application will actually run with.
	applyDefaults(cfg)

	if err := validate(cfg); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}

	return cfg, nil
}

// splitList splits a comma-separated environment value into its trimmed,
// non-empty items.
func splitList(value string) []string {
	var items []string

	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}

	return items
}

// loader decodes individual configuration subtrees out of a koanf instance.
type loader struct {
	k *koanf.Koanf
}

// Section decodes the configuration subtree at path into a freshly allocated
// T. It is a generic method (Go 1.27): the decoded type is chosen by each
// caller and has nothing to do with the receiver, so it cannot be hoisted onto
// loader as a type parameter the way pre-1.27 Go would have forced.
func (l *loader) Section[T any](path string) (T, error) {
	var out T

	if err := l.k.Unmarshal(path, &out); err != nil {
		return out, fmt.Errorf("unmarshaling %s config: %w", path, err)
	}

	return out, nil
}

// decodeSections assembles a Config from the individual subtrees so that a
// malformed section names itself in the error instead of failing the whole
// document anonymously.
func decodeSections(l *loader) (*Config, error) {
	app, err := l.Section[AppConfig]("app")
	if err != nil {
		return nil, err
	}

	logCfg, err := l.Section[LogConfig]("log")
	if err != nil {
		return nil, err
	}

	httpCfg, err := l.Section[HTTPConfig]("http")
	if err != nil {
		return nil, err
	}

	retry, err := l.Section[RetryConfig]("retry")
	if err != nil {
		return nil, err
	}

	metrics, err := l.Section[MetricsConfig]("metrics")
	if err != nil {
		return nil, err
	}

	heartbeat, err := l.Section[HeartbeatConfig]("heartbeat")
	if err != nil {
		return nil, err
	}

	alerters, err := l.Section[map[string]AlerterConfig]("alerters")
	if err != nil {
		return nil, err
	}

	targets, err := l.Section[[]domain.Target]("targets")
	if err != nil {
		return nil, err
	}

	reports, err := l.Section[[]ReportConfig]("reports")
	if err != nil {
		return nil, err
	}

	return &Config{
		App:       app,
		Log:       logCfg,
		HTTP:      httpCfg,
		Retry:     retry,
		Metrics:   metrics,
		Heartbeat: heartbeat,
		Alerters:  alerters,
		Targets:   targets,
		Reports:   reports,
	}, nil
}

// ProvideConfig is the fx-compatible provider that loads configuration and
// exposes each section as a separate dependency.
func ProvideConfig(params CLIParams) (Sections, error) {
	cfg, err := Load(params.ConfigPath)
	if err != nil {
		return Sections{}, err
	}

	if params.Mode != "" {
		if err := validateMode(params.Mode); err != nil {
			return Sections{}, fmt.Errorf("-mode flag: %w", err)
		}

		cfg.App.Mode = params.Mode
	}

	if params.LogFormat != "" {
		if _, ok := logger.ParseFormat(params.LogFormat); !ok {
			return Sections{}, fmt.Errorf("-log-format flag: invalid format %q (must be %q or %q)",
				params.LogFormat, logger.FormatText, logger.FormatJSON)
		}

		cfg.Log.Format = params.LogFormat
	}

	// The flag adds a file rather than replacing the outputs, so a console
	// run still prints.
	if params.LogFile != "" {
		logFile := logger.ParseOutput(params.LogFile)
		if !slices.Contains(cfg.Log.Output, logFile) {
			cfg.Log.Output = append(cfg.Log.Output, logFile)
		}
	}

	return Sections{
		App:       cfg.App,
		Log:       cfg.Log,
		HTTP:      cfg.HTTP,
		Retry:     cfg.Retry,
		Metrics:   cfg.Metrics,
		Heartbeat: cfg.Heartbeat,
		Alerters:  cfg.Alerters,
		Targets:   cfg.Targets,
		Reports:   cfg.Reports,
	}, nil
}

func applySMTPDefaults(a *AlerterConfig) {
	if a.TLS == "" {
		a.TLS = string(alerter.SMTPTLSStartTLS)
	}
	if a.Port == 0 {
		a.Port = alerter.SMTPTLS(a.TLS).DefaultPort()
	}
	if a.Auth == "" && a.Username != "" {
		a.Auth = DefaultSMTPAuth
	}
}

func applyDefaults(cfg *Config) {
	if cfg.Log.Level == "" {
		cfg.Log.Level = cfg.App.LogLevel
	}
	if cfg.Log.Level == "" {
		cfg.Log.Level = DefaultLogLevel
	}
	// "STDOUT" names the stream, as "INFO" names the level, rather than a
	// file in the working directory.
	for i, out := range cfg.Log.Output {
		cfg.Log.Output[i] = logger.ParseOutput(out)
	}

	cfg.Heartbeat.Method = strings.ToUpper(cfg.Heartbeat.Method)
	if cfg.Heartbeat.Method == "" {
		cfg.Heartbeat.Method = DefaultHeartbeatMethod
	}
	if cfg.Heartbeat.Proxy == "" {
		cfg.Heartbeat.Proxy = cfg.HTTP.Proxy
	}
	if cfg.Heartbeat.Timeout == 0 {
		cfg.Heartbeat.Timeout = cfg.HTTP.Timeout
	}

	for name, a := range cfg.Alerters {
		if a.Timeout == 0 {
			a.Timeout = DefaultAlerterTimeout
		}
		// One http.proxy covers the alerts as well as the checks; an alerter
		// only needs its own when the two must take different routes.
		if a.Proxy == "" {
			a.Proxy = cfg.HTTP.Proxy
		}
		if a.Type == AlerterTypeSMTP {
			applySMTPDefaults(&a)
		}
		cfg.Alerters[name] = a
	}

	for i := range cfg.Reports {
		if cfg.Reports[i].Include == "" {
			cfg.Reports[i].Include = DefaultReportInclude
		}
	}

	for i := range cfg.Targets {
		t := &cfg.Targets[i]

		if t.Proxy == "" {
			t.Proxy = cfg.HTTP.Proxy
		}
		// Zero inherits; a negative window stays negative and means "off".
		if t.CertExpiryWarning == 0 {
			t.CertExpiryWarning = cfg.HTTP.CertExpiryWarning
		}

		if t.Method == "" {
			t.Method = DefaultTargetMethod
		}
		if t.Timeout == 0 {
			t.Timeout = cfg.HTTP.Timeout
		}
		if t.Interval == 0 {
			t.Interval = DefaultTargetInterval
		}
		if t.ExpectedStatus == 0 {
			t.ExpectedStatus = DefaultExpectedStatus
		}
	}
}

func validate(cfg *Config) error {
	if err := validateMode(cfg.App.Mode); err != nil {
		return fmt.Errorf("app.mode: %w", err)
	}

	if _, ok := logger.ParseLevel(cfg.App.LogLevel); cfg.App.LogLevel != "" && !ok {
		return fmt.Errorf("invalid app.log_level: %q (must be debug, info, warn or error)", cfg.App.LogLevel)
	}

	if err := validateLog(cfg.Log); err != nil {
		return err
	}

	// A non-positive value would turn the checker's semaphore into an
	// unbuffered channel nobody ever reads from, hanging every check.
	if cfg.App.Concurrency < 1 {
		return fmt.Errorf("app.concurrency must be at least 1, got %d", cfg.App.Concurrency)
	}

	if cfg.App.ReminderMultiplier < 0 {
		return fmt.Errorf("app.reminder_multiplier must be non-negative, got %d", cfg.App.ReminderMultiplier)
	}

	if cfg.HTTP.Timeout <= 0 {
		return fmt.Errorf("http.timeout must be positive, got %s", cfg.HTTP.Timeout)
	}

	if err := proxy.Validate(cfg.HTTP.Proxy); err != nil {
		return fmt.Errorf("http.proxy: %w", err)
	}

	if cfg.HTTP.CertExpiryWarning < 0 {
		return fmt.Errorf("http.cert_expiry_warning must not be negative, got %s (use 0 to turn it off)", cfg.HTTP.CertExpiryWarning)
	}

	if err := validateRetry(cfg.Retry); err != nil {
		return err
	}

	if cfg.Metrics.Listen != "" {
		if _, _, err := net.SplitHostPort(cfg.Metrics.Listen); err != nil {
			return fmt.Errorf("metrics.listen: %w", err)
		}
	}

	if err := validateHeartbeat(cfg.Heartbeat); err != nil {
		return fmt.Errorf("heartbeat.%w", err)
	}

	if err := validateAlerters(cfg.Alerters); err != nil {
		return err
	}

	if err := validateReports(cfg.Reports, cfg.Alerters); err != nil {
		return err
	}

	return validateTargets(cfg.Targets)
}

func validateMode(mode string) error {
	if mode != ModeOneshot && mode != ModeContinuous {
		return fmt.Errorf("invalid mode: %q (must be %q or %q)", mode, ModeOneshot, ModeContinuous)
	}

	return nil
}

func validateLog(l LogConfig) error {
	if _, ok := logger.ParseLevel(l.Level); !ok {
		return fmt.Errorf("invalid log.level: %q (must be debug, info, warn or error)", l.Level)
	}

	if _, ok := logger.ParseFormat(l.Format); !ok {
		return fmt.Errorf("invalid log.format: %q (must be %q or %q)", l.Format, logger.FormatText, logger.FormatJSON)
	}

	if len(l.Output) == 0 {
		return fmt.Errorf("log.output needs at least one destination")
	}

	for i, out := range l.Output {
		if strings.TrimSpace(out) == "" {
			return fmt.Errorf("log.output[%d] is empty", i)
		}
		// Two handlers on one file would write every record twice.
		if slices.Contains(l.Output[:i], out) {
			return fmt.Errorf("log.output[%d]: %q is listed twice", i, out)
		}
	}

	return nil
}

func validateRetry(r RetryConfig) error {
	// Zero attempts would report every target as down without ever sending
	// a request.
	if r.MaxAttempts < 1 {
		return fmt.Errorf("retry.max_attempts must be at least 1, got %d", r.MaxAttempts)
	}
	if r.InitialWait <= 0 {
		return fmt.Errorf("retry.initial_wait must be positive, got %s", r.InitialWait)
	}
	if r.MaxWait < r.InitialWait {
		return fmt.Errorf("retry.max_wait (%s) must be greater than or equal to retry.initial_wait (%s)", r.MaxWait, r.InitialWait)
	}
	if r.Multiplier < 1 {
		return fmt.Errorf("retry.multiplier must be at least 1, got %v", r.Multiplier)
	}

	return nil
}

// validateHeartbeat checks the heartbeat settings when a URL turns it on.
// Each error starts with the key it is about, for the caller to prefix.
func validateHeartbeat(h HeartbeatConfig) error {
	if h.URL == "" {
		return nil
	}

	// The url holds a secret token, so no error repeats it.
	u, err := url.Parse(h.URL)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}

		return fmt.Errorf("url is not a valid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url must use the http or https scheme, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("url is missing a host")
	}

	// time.NewTicker panics on a non-positive interval.
	if h.Interval <= 0 {
		return fmt.Errorf("interval must be positive, got %s", h.Interval)
	}
	if h.Timeout <= 0 {
		return fmt.Errorf("timeout must be positive, got %s", h.Timeout)
	}
	if !slices.Contains(heartbeatMethods, h.Method) {
		return fmt.Errorf("method %q must be one of %s", h.Method, strings.Join(heartbeatMethods, ", "))
	}

	if err := proxy.Validate(h.Proxy); err != nil {
		return fmt.Errorf("proxy: %w", err)
	}

	return nil
}

func validateAlerters(alerters map[string]AlerterConfig) error {
	for name, a := range alerters {
		if !a.Enabled {
			continue
		}

		switch a.Type {
		case AlerterTypeTelegram:
			if a.BotToken == "" {
				return fmt.Errorf("alerters.%s.bot_token is required when enabled", name)
			}
			if a.ChatID == "" {
				return fmt.Errorf("alerters.%s.chat_id is required when enabled", name)
			}
		case AlerterTypeMattermost:
			if a.WebhookURL == "" {
				return fmt.Errorf("alerters.%s.webhook_url is required when enabled", name)
			}
		case AlerterTypeSMTP:
			if err := validateSMTP(a); err != nil {
				return fmt.Errorf("alerters.%s.%w", name, err)
			}
		case "":
			return fmt.Errorf("alerters.%s.type is required", name)
		default:
			return fmt.Errorf("alerters.%s.type %q is not supported", name, a.Type)
		}

		// A zero timeout means "no timeout" to the underlying HTTP client,
		// which lets a hung alert block health checks.
		if a.Timeout <= 0 {
			return fmt.Errorf("alerters.%s.timeout must be positive, got %s", name, a.Timeout)
		}

		if err := proxy.Validate(a.Proxy); err != nil {
			return fmt.Errorf("alerters.%s.proxy: %w", name, err)
		}

		for _, kind := range a.Kinds {
			if !slices.Contains(domain.Kinds(), kind) {
				return fmt.Errorf("alerters.%s.kinds: unknown kind %q (must be failure, reminder, recovery or report)", name, kind)
			}
		}
	}

	return nil
}

func validateReports(reports []ReportConfig, alerters map[string]AlerterConfig) error {
	seen := make(map[string]int, len(reports))

	for i, r := range reports {
		if r.Name == "" {
			return fmt.Errorf("reports[%d]: name is required", i)
		}
		if j, ok := seen[r.Name]; ok {
			return fmt.Errorf("reports[%d]: duplicate name %q (already used by reports[%d])", i, r.Name, j)
		}
		seen[r.Name] = i

		loc, err := r.Location()
		if err != nil {
			return fmt.Errorf("reports[%d] (%s): time_zone: %w", i, r.Name, err)
		}

		if r.Schedule == "" {
			return fmt.Errorf("reports[%d] (%s): schedule is required", i, r.Name)
		}
		schedule, err := cron.Parse(r.Schedule)
		if err != nil {
			return fmt.Errorf("reports[%d] (%s): schedule: %w", i, r.Name, err)
		}
		// A date such as February 30 parses but never comes.
		if _, ok := schedule.Next(time.Now(), loc); !ok {
			return fmt.Errorf("reports[%d] (%s): schedule %q never matches", i, r.Name, r.Schedule)
		}

		switch r.Include {
		case domain.ReportIncludeNone, domain.ReportIncludeSummary, domain.ReportIncludeFull:
		default:
			return fmt.Errorf("reports[%d] (%s): include %q must be %q, %q or %q", i, r.Name, r.Include,
				domain.ReportIncludeNone, domain.ReportIncludeSummary, domain.ReportIncludeFull)
		}

		for _, name := range r.Alerters {
			a, ok := alerters[name]
			if !ok {
				return fmt.Errorf("reports[%d] (%s): alerters: no alerter is named %q", i, r.Name, name)
			}
			// The alerter would drop every report it is sent.
			if !a.Receives(domain.KindReport) {
				return fmt.Errorf("reports[%d] (%s): alerters: alerter %q does not list \"report\" in its kinds", i, r.Name, name)
			}
		}
	}

	return nil
}

// validateSMTP checks the fields of an smtp alerter. Each error starts with
// the key it is about, for the caller to prefix with the alerter.
func validateSMTP(a AlerterConfig) error {
	if a.Host == "" {
		return fmt.Errorf("host is required when enabled")
	}
	switch alerter.SMTPTLS(a.TLS) {
	case alerter.SMTPTLSStartTLS, alerter.SMTPTLSImplicit, alerter.SMTPTLSNone:
	default:
		return fmt.Errorf("tls %q must be %q, %q or %q", a.TLS,
			alerter.SMTPTLSStartTLS, alerter.SMTPTLSImplicit, alerter.SMTPTLSNone)
	}

	if a.Port < 1 || a.Port > 65535 {
		return fmt.Errorf("port %d is not a valid port", a.Port)
	}

	auth, err := alerter.ParseSMTPAuth(a.Auth)
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if auth != gomail.SMTPAuthNoAuth && a.Username == "" {
		return fmt.Errorf("username is required when auth is %q", a.Auth)
	}
	if a.Username != "" && a.Password == "" {
		return fmt.Errorf("password is required when username is set")
	}

	if a.From == "" {
		return fmt.Errorf("from is required when enabled")
	}
	if _, err := mail.ParseAddress(a.From); err != nil {
		return fmt.Errorf("from %q is not a valid address: %w", a.From, err)
	}
	if len(a.To) == 0 {
		return fmt.Errorf("to needs at least one address")
	}
	for _, to := range a.To {
		if _, err := mail.ParseAddress(to); err != nil {
			return fmt.Errorf("to %q is not a valid address: %w", to, err)
		}
	}

	// SMTP is not HTTP: only a SOCKS5 proxy can carry it. The proxy may be
	// inherited from http.proxy, hence the hint.
	if a.Proxy != "" && a.Proxy != proxy.Direct && proxy.Validate(a.Proxy) == nil && !proxy.IsSOCKS(a.Proxy) {
		return fmt.Errorf("proxy %q is an HTTP proxy, which cannot carry SMTP; "+
			"give the alerter a socks5:// proxy or proxy = %q", proxy.Label(a.Proxy), proxy.Direct)
	}

	return nil
}

func validateTargets(targets []domain.Target) error {
	if len(targets) == 0 {
		return fmt.Errorf("no targets configured")
	}

	seen := make(map[string]int, len(targets))

	for i, t := range targets {
		if t.Name == "" {
			return fmt.Errorf("target[%d]: name is required", i)
		}
		if t.URL == "" {
			return fmt.Errorf("target[%d] (%s): url is required", i, t.Name)
		}

		if j, ok := seen[t.Name]; ok {
			return fmt.Errorf("target[%d]: duplicate name %q (already used by target[%d])", i, t.Name, j)
		}
		seen[t.Name] = i

		u, err := url.Parse(t.URL)
		if err != nil {
			return fmt.Errorf("target[%d] (%s): invalid url %q: %w", i, t.Name, t.URL, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != domain.SchemeTCP {
			return fmt.Errorf("target[%d] (%s): url %q must use the http, https or tcp scheme", i, t.Name, t.URL)
		}
		if u.Host == "" {
			return fmt.Errorf("target[%d] (%s): url %q is missing a host", i, t.Name, t.URL)
		}
		if u.Scheme == domain.SchemeTCP && u.Port() == "" {
			return fmt.Errorf("target[%d] (%s): url %q must name a port (tcp://host:port)", i, t.Name, t.URL)
		}

		// time.NewTicker panics on a non-positive interval, which would take
		// the whole process down.
		if t.Interval <= 0 {
			return fmt.Errorf("target[%d] (%s): interval must be positive, got %s", i, t.Name, t.Interval)
		}
		if t.Timeout <= 0 {
			return fmt.Errorf("target[%d] (%s): timeout must be positive, got %s", i, t.Name, t.Timeout)
		}
		// expected_status, method and headers mean nothing to a TCP connect.
		if !t.IsTCP() && (t.ExpectedStatus < 100 || t.ExpectedStatus > 599) {
			return fmt.Errorf("target[%d] (%s): expected_status %d is not a valid HTTP status code", i, t.Name, t.ExpectedStatus)
		}
		if err := proxy.Validate(t.Proxy); err != nil {
			return fmt.Errorf("target[%d] (%s): proxy: %w", i, t.Name, err)
		}
		// An HTTP proxy only forwards HTTP; a TCP connect needs SOCKS5. The
		// proxy may be inherited from http.proxy, hence the hint.
		if t.IsTCP() && t.Proxy != "" && t.Proxy != proxy.Direct && !proxy.IsSOCKS(t.Proxy) {
			return fmt.Errorf("target[%d] (%s): proxy %q is an HTTP proxy, which cannot carry a tcp:// check; "+
				"give the target a socks5:// proxy or proxy = %q", i, t.Name, proxy.Label(t.Proxy), proxy.Direct)
		}
	}

	return nil
}
