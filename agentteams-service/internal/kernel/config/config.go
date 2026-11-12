// Package config resolves agentteams-service configuration from the command
// line, the environment, and built-in defaults.
//
// Precedence (highest first): command-line flag > environment variable
// (AGENTTEAMS_SERVICE_*) > default. R1 intentionally does not support YAML
<<<<<<< HEAD
// file configuration (独立 go.mod、独立进程).
=======
// file configuration (54 号 §3：独立 go.mod、独立进程).
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
package config

import (
	"flag"
	"fmt"
	"os"
<<<<<<< HEAD
	"strconv"
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	"strings"
	"time"
)

// EnvPrefix is the environment variable prefix for all service settings.
const EnvPrefix = "AGENTTEAMS_SERVICE"

<<<<<<< HEAD
// Frozen values — not operator-tunable. Consumed by auth (token
=======
// Frozen values (58 号) — not operator-tunable. Consumed by auth (token
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
// review cache) and later slices; kept here as the single source.
const (
	ReviewCacheTTL    = 60 * time.Second // token-review 按 jti 缓存 60s
	IdempotencyTTL    = 24 * time.Hour   // idempotency_keys 保留 24h
	ReplayWindow      = 5 * time.Minute  // X-AT-Timestamp ±5min 重放窗
	LeaseTTL          = 30 * time.Second // kernel:upgrade 租约时长
<<<<<<< HEAD
	MaxOutboxAttempts = 5                // 5 次死信
=======
	MaxOutboxAttempts = 5                // 5 次死信（54 号 §4.4）
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	OutboxBackoffBase = 5 * time.Second  // 指数退避 5s*2^(n-1)
	OutboxBackoffCap  = 5 * time.Minute
)

// Environment variable names.
const (
<<<<<<< HEAD
	EnvListenAddr           = EnvPrefix + "_LISTEN_ADDR"
	EnvUDS                  = EnvPrefix + "_UDS"
	EnvEnabled              = EnvPrefix + "_ENABLED"
	EnvServiceID            = EnvPrefix + "_SERVICE_ID"
	EnvResDSN               = EnvPrefix + "_RES_DSN"
	EnvOpsDSN               = EnvPrefix + "_OPS_DSN"
	EnvWorkDSN              = EnvPrefix + "_WORK_DSN"
	EnvCfgDSN               = EnvPrefix + "_CFG_DSN"
	EnvClaimsSecret         = EnvPrefix + "_CLAIMS_SECRET"
	EnvClaimsSecretPrevious = EnvPrefix + "_CLAIMS_SECRET_PREVIOUS"
	EnvClaimsAudience       = EnvPrefix + "_CLAIMS_AUDIENCE"
	EnvClaimsV0Disabled     = EnvPrefix + "_CLAIMS_V0_DISABLED"
	EnvMemDSN               = EnvPrefix + "_MEM_DSN"
	EnvControllerURL        = EnvPrefix + "_CONTROLLER_URL"
	EnvInternalToken        = EnvPrefix + "_INTERNAL_TOKEN"
	EnvDefaultWorkerRuntime = EnvPrefix + "_DEFAULT_WORKER_RUNTIME"
	EnvDefaultModel         = EnvPrefix + "_DEFAULT_MODEL"
	EnvOutboxInterval       = EnvPrefix + "_OUTBOX_INTERVAL"
	EnvSchedulerEnabled     = EnvPrefix + "_SCHEDULER_ENABLED"
	EnvSchedulerInterval    = EnvPrefix + "_SCHEDULER_INTERVAL"
	EnvSchedulerGrace       = EnvPrefix + "_SCHEDULER_GRACE"
	EnvModulesEnabled       = EnvPrefix + "_MODULES_ENABLED"
	EnvModulesDir           = EnvPrefix + "_MODULES_DIR"
	EnvModulesTrustedKey    = EnvPrefix + "_MODULES_TRUSTED_KEY"
	EnvModulesChannels      = EnvPrefix + "_MODULES_CHANNELS"
	EnvNotifyChannel        = EnvPrefix + "_NOTIFY_DEFAULT_CHANNEL"
	EnvNotifyTarget         = EnvPrefix + "_NOTIFY_DEFAULT_TARGET"
	EnvTaskForgeSupervised  = EnvPrefix + "_TASKFORGE_SUPERVISED"
	EnvTaskForgeBin         = EnvPrefix + "_TASKFORGE_BIN"
	EnvModuleSocketDir      = EnvPrefix + "_MODULE_SOCKET_DIR"
	EnvProtocolEnforce      = EnvPrefix + "_PROTOCOL_ENFORCE"
	EnvReadThrough          = EnvPrefix + "_READ_THROUGH"
	EnvLogLevel             = EnvPrefix + "_LOG_LEVEL"
	EnvShutdownTimeout      = EnvPrefix + "_SHUTDOWN_TIMEOUT"
	EnvPowerContextEnabled  = EnvPrefix + "_POWERCONTEXT_ENABLED"
	EnvPowerContextProxy    = EnvPrefix + "_POWERCONTEXT_PROXY_ENABLED"
	EnvPowerContextActor    = EnvPrefix + "_POWERCONTEXT_REQUIRE_ACTOR"
	EnvPowerContextDir      = EnvPrefix + "_POWERCONTEXT_DIR"
	EnvPowerContextPython   = EnvPrefix + "_POWERCONTEXT_PYTHON"
	EnvPowerContextSocket   = EnvPrefix + "_POWERCONTEXT_SOCKET"
=======
	EnvListenAddr      = EnvPrefix + "_LISTEN_ADDR"
	EnvUDS             = EnvPrefix + "_UDS"
	EnvResDSN          = EnvPrefix + "_RES_DSN"
	EnvOpsDSN          = EnvPrefix + "_OPS_DSN"
	EnvControllerURL   = EnvPrefix + "_CONTROLLER_URL"
	EnvInternalToken   = EnvPrefix + "_INTERNAL_TOKEN"
	EnvLogLevel        = EnvPrefix + "_LOG_LEVEL"
	EnvShutdownTimeout = EnvPrefix + "_SHUTDOWN_TIMEOUT"
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
)

// Defaults applied when neither flag nor environment variable is set.
const (
	DefaultListenAddr      = ":8080"
	DefaultLogLevel        = "info"
	DefaultShutdownTimeout = 15 * time.Second
<<<<<<< HEAD
	// DefaultWorkerRuntime is the service-side mirror of the controller's
	// defaultWorkerRuntime (ResolveRuntime fallback, interface.go:91).
	DefaultWorkerRuntime = "openclaw"
	// DefaultOutboxInterval is the dispatcher poll period (R1 value).
	DefaultOutboxInterval = 5 * time.Second
	// DefaultSchedulerInterval is the task scheduler tick period (T5).
	DefaultSchedulerInterval = 10 * time.Second
	// DefaultSchedulerGrace is the cron/interval misfire grace (23 §1).
	DefaultSchedulerGrace = 10 * time.Minute
	// DefaultModulesDir is the kernel module install root (55 §3).
	DefaultModulesDir = "/var/lib/agentteams/modules"
	// DefaultServiceID identifies the instance in ops.upgrade_leases and
	// audit rows when AGENTTEAMS_SERVICE_SERVICE_ID is not set.
	DefaultServiceID = "agentteams-service"
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
)

// Config holds the resolved service configuration.
type Config struct {
	// ListenAddr is the TCP listen address for the public HTTP face.
	ListenAddr string
	// UDS is the Unix domain socket path for the internal health face.
	// Empty means the UDS face is disabled.
	UDS string
<<<<<<< HEAD
	// Enabled switches the service API on (G1 dual mode):
	// disabled (default) = the controller's current state, the service
	// boots nothing and exits 0; enabled = the 5 public worker routes are
	// served.
	Enabled bool
	// ServiceID identifies this instance (upgrade lease holder, audit
	// correlation). Default: DefaultServiceID.
	ServiceID string
	// ResDSN is the MySQL/OceanBase DSN for the res schema.
	// Required when Enabled. No default: credentials from the environment.
	ResDSN string
	// OpsDSN is the MySQL/OceanBase DSN for the ops schema.
	// Required when Enabled. No default.
	OpsDSN string
	// WorkDSN is the MySQL/OceanBase DSN for the work schema (task module).
	// Optional: empty leaves the task module disabled and skips work
	// migrations. No default.
	WorkDSN string
	// CfgDSN is the MySQL/OceanBase DSN for the cfg schema (config module).
	// Optional: empty leaves the config module disabled and skips cfg
	// migrations. No default.
	CfgDSN string
	// ClaimsSecret verifies the controller's X-Atf-Signature claims on the
	// internal task routes. Required when WorkDSN is set.
	ClaimsSecret string
	// ClaimsSecretPrevious is the overlapping key during rotation (optional).
	ClaimsSecretPrevious string
	// ClaimsAudience is the v1 audience this service accepts (default
	// "agentteams-service"); legacy v0 claims carry no audience.
	ClaimsAudience string
	// ClaimsV0Disabled rejects the legacy v0 claims fallback (v0 has no
	// audience binding and no replay check). Default false keeps the
	// fallback for emitters still signing v0; set true once every emitter
	// signs v1 (AGENTTEAMS_CLAIMS_V0_DISABLED).
	ClaimsV0Disabled bool
	// MemDSN is the optional MySQL/OceanBase DSN for the mem schema
	// (PowerContext anchor registry). Empty leaves mem features off.
	MemDSN string
	// ControllerURL is the base URL of agentteams-controller's internal
	// API (token-review / provision / deprovision / execution).
	// Required when Enabled.
	ControllerURL string
	// InternalToken is the shared secret for service<->controller internal
	// calls. Required when Enabled.
	InternalToken string
	// DefaultWorkerRuntime mirrors the controller's defaultWorkerRuntime
	// (applied when the create request omits runtime).
	DefaultWorkerRuntime string
	// DefaultModel mirrors the controller's defaultWorkerModel (applied
	// when the create request omits model). Empty = no service-side default.
	DefaultModel string
	// ReadThrough refreshes teams/humans from the controller on GET/list
	// (the controller is authoritative; projections can lag reconcile).
	ReadThrough bool
	// OutboxInterval is the outbox dispatcher poll period.
	OutboxInterval time.Duration
	// SchedulerEnabled starts the task scheduler/scanner loop (T5/T6).
	SchedulerEnabled bool
	// SchedulerInterval is the tick period.
	SchedulerInterval time.Duration
	// SchedulerGrace is the misfire grace.
	SchedulerGrace time.Duration
	// ModulesEnabled exposes /internal/v1/self/* and the module manager.
	ModulesEnabled bool
	// ModulesDir is the versioned module install root.
	ModulesDir string
	// ModulesTrustedKey is an optional base64 ed25519 public key path; when
	// set, bundles must carry a valid bundle.sig.
	ModulesTrustedKey string
	// ModulesChannels restricts installable module channels (empty = all).
	ModulesChannels []string
	// NotifyDefaultChannel/Target route outbox events with no explicit route
	// (empty channel = durable queue for an external adapter).
	NotifyDefaultChannel string
	NotifyDefaultTarget  string
	// TaskForgeSupervised runs the task module as a supervised UDS process
	// instead of mounting the handlers in-process (design 60).
	TaskForgeSupervised bool
	// ProtocolEnforce enables the upstream W2 review/decision gates.
	ProtocolEnforce bool
	// TaskForgeBin is the module binary path (default: found in PATH).
	TaskForgeBin string
	// ModuleSocketDir is the UDS directory for supervised modules.
	ModuleSocketDir string
	// ModulesChannelsRaw is the comma-separated flag/env input.
	ModulesChannelsRaw string
=======
	// ResDSN is the MySQL/OceanBase DSN for the res schema (58 §4).
	// Required. No default: credentials must come from the environment.
	ResDSN string
	// OpsDSN is the MySQL/OceanBase DSN for the ops schema (58 §4).
	// Required. No default.
	OpsDSN string
	// ControllerURL is the base URL of agentteams-controller's internal
	// API (provision / deprovision / execution, 58 §5). Consumed by later slices.
	ControllerURL string
	// InternalToken is the shared secret for service<->controller internal
	// calls. Consumed by later slices.
	InternalToken string
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	// LogLevel is one of debug, info, warn, error.
	LogLevel string
	// ShutdownTimeout bounds graceful shutdown (HTTP drain + module stop + DB close).
	ShutdownTimeout time.Duration
<<<<<<< HEAD
	// PowerContextEnabled starts the PC adapter as a kernel module.
	PowerContextEnabled bool
	// PowerContextProxyEnabled mounts the exact internal /internal/v1/mem
	// allowlist. The caller is the internal token holder; this does not yet
	// resolve actor ACL/anchor scopes.
	PowerContextProxyEnabled bool
	// PowerContextRequireActor requires X-AT-Actor-* headers and checks that
	// the actor's anchor scope equals the request scope_id.
	PowerContextRequireActor bool
	// PowerContextDir is the module directory containing adapter.py.
	PowerContextDir string
	// PowerContextPython is the absolute Python executable for the pinned PC venv.
	PowerContextPython string
	// PowerContextSocket is the absolute UDS path for the PC server.
	PowerContextSocket string
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
}

// Load resolves the configuration from args (command line, without program
// name), the environment, and defaults, in that precedence order.
func Load(args []string) (*Config, error) {
	cfg := &Config{
		ListenAddr:      DefaultListenAddr,
		LogLevel:        DefaultLogLevel,
		ShutdownTimeout: DefaultShutdownTimeout,
<<<<<<< HEAD
		ReadThrough:     true,
	}

	cfg.ServiceID = DefaultServiceID
	cfg.DefaultWorkerRuntime = DefaultWorkerRuntime
	cfg.OutboxInterval = DefaultOutboxInterval
	cfg.SchedulerInterval = DefaultSchedulerInterval
	cfg.SchedulerGrace = DefaultSchedulerGrace
	cfg.ModulesDir = DefaultModulesDir
	cfg.TaskForgeBin = "taskforge"
	cfg.ModuleSocketDir = "/run/agentteams/modules"

=======
	}

>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	fs := flag.NewFlagSet("agentteams-service", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&cfg.ListenAddr, "listen-addr", cfg.ListenAddr, "TCP listen address (env "+EnvListenAddr+")")
	fs.StringVar(&cfg.UDS, "uds", cfg.UDS, "Unix socket path for the internal health face, empty to disable (env "+EnvUDS+")")
<<<<<<< HEAD
	fs.BoolVar(&cfg.Enabled, "enabled", cfg.Enabled, "serve the public worker API (G1 dual mode; env "+EnvEnabled+")")
	fs.StringVar(&cfg.ServiceID, "service-id", cfg.ServiceID, "instance identity for lease/audit (env "+EnvServiceID+")")
	fs.StringVar(&cfg.ResDSN, "res-dsn", cfg.ResDSN, "MySQL DSN for the res schema, required when enabled (env "+EnvResDSN+")")
	fs.StringVar(&cfg.OpsDSN, "ops-dsn", cfg.OpsDSN, "MySQL DSN for the ops schema, required when enabled (env "+EnvOpsDSN+")")
	fs.StringVar(&cfg.WorkDSN, "work-dsn", cfg.WorkDSN, "MySQL DSN for the work schema (task module), optional (env "+EnvWorkDSN+")")
	fs.StringVar(&cfg.CfgDSN, "cfg-dsn", cfg.CfgDSN, "MySQL DSN for the cfg schema (config module), optional (env "+EnvCfgDSN+")")
	fs.StringVar(&cfg.ClaimsSecret, "claims-secret", cfg.ClaimsSecret, "HMAC secret for controller task claims, required with work-dsn (env "+EnvClaimsSecret+")")
	fs.StringVar(&cfg.ClaimsSecretPrevious, "claims-secret-previous", cfg.ClaimsSecretPrevious, "previous HMAC secret during rotation (env "+EnvClaimsSecretPrevious+")")
	fs.StringVar(&cfg.ClaimsAudience, "claims-audience", cfg.ClaimsAudience, "v1 claims audience, default agentteams-service (env "+EnvClaimsAudience+")")
	fs.BoolVar(&cfg.ClaimsV0Disabled, "claims-v0-disabled", cfg.ClaimsV0Disabled, "reject legacy v0 claims fallback (env "+EnvClaimsV0Disabled+")")
	fs.StringVar(&cfg.MemDSN, "mem-dsn", cfg.MemDSN, "optional MySQL DSN for the mem schema (env "+EnvMemDSN+")")
	fs.StringVar(&cfg.ControllerURL, "controller-url", cfg.ControllerURL, "controller internal API base URL, required when enabled (env "+EnvControllerURL+")")
	fs.StringVar(&cfg.InternalToken, "internal-token", cfg.InternalToken, "service<->controller shared secret, required when enabled (env "+EnvInternalToken+")")
	fs.StringVar(&cfg.DefaultWorkerRuntime, "default-worker-runtime", cfg.DefaultWorkerRuntime, "runtime applied when a create request omits it (env "+EnvDefaultWorkerRuntime+")")
	fs.StringVar(&cfg.DefaultModel, "default-model", cfg.DefaultModel, "model applied when a create request omits it (env "+EnvDefaultModel+")")
	fs.BoolVar(&cfg.ReadThrough, "read-through", cfg.ReadThrough, "refresh teams/humans from controller on reads (env "+EnvReadThrough+")")
	fs.DurationVar(&cfg.OutboxInterval, "outbox-interval", cfg.OutboxInterval, "outbox dispatcher poll period (env "+EnvOutboxInterval+")")
	fs.BoolVar(&cfg.SchedulerEnabled, "scheduler-enabled", cfg.SchedulerEnabled, "start the task scheduler/scanner (env "+EnvSchedulerEnabled+")")
	fs.DurationVar(&cfg.SchedulerInterval, "scheduler-interval", cfg.SchedulerInterval, "scheduler tick period (env "+EnvSchedulerInterval+")")
	fs.DurationVar(&cfg.SchedulerGrace, "scheduler-grace", cfg.SchedulerGrace, "scheduler misfire grace (env "+EnvSchedulerGrace+")")
	fs.BoolVar(&cfg.ModulesEnabled, "modules-enabled", cfg.ModulesEnabled, "expose the kernel module manager (env "+EnvModulesEnabled+")")
	fs.StringVar(&cfg.ModulesDir, "modules-dir", cfg.ModulesDir, "module install root (env "+EnvModulesDir+")")
	fs.StringVar(&cfg.ModulesTrustedKey, "modules-trusted-key", cfg.ModulesTrustedKey, "ed25519 public key for bundle signatures (env "+EnvModulesTrustedKey+")")
	fs.StringVar(&cfg.ModulesChannelsRaw, "modules-channels", cfg.ModulesChannelsRaw, "allowed module channels, comma separated (env "+EnvModulesChannels+")")
	fs.StringVar(&cfg.NotifyDefaultChannel, "notify-default-channel", cfg.NotifyDefaultChannel, "default notification channel: webhook|log|queue (env "+EnvNotifyChannel+")")
	fs.StringVar(&cfg.NotifyDefaultTarget, "notify-default-target", cfg.NotifyDefaultTarget, "default notification target (env "+EnvNotifyTarget+")")
	fs.BoolVar(&cfg.TaskForgeSupervised, "taskforge-supervised", cfg.TaskForgeSupervised, "run taskforge as a supervised UDS process (env "+EnvTaskForgeSupervised+")")
	fs.StringVar(&cfg.TaskForgeBin, "taskforge-bin", cfg.TaskForgeBin, "taskforge module binary (env "+EnvTaskForgeBin+")")
	fs.StringVar(&cfg.ModuleSocketDir, "module-socket-dir", cfg.ModuleSocketDir, "module UDS directory (env "+EnvModuleSocketDir+")")
	fs.BoolVar(&cfg.ProtocolEnforce, "protocol-enforce", cfg.ProtocolEnforce, "enforce upstream W2 review/decision gates (env "+EnvProtocolEnforce+")")
	fs.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "log level: debug|info|warn|error (env "+EnvLogLevel+")")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", cfg.ShutdownTimeout, "graceful shutdown deadline (env "+EnvShutdownTimeout+")")
	fs.BoolVar(&cfg.PowerContextEnabled, "powercontext-enabled", cfg.PowerContextEnabled, "start the PowerContext module (env "+EnvPowerContextEnabled+")")
	fs.BoolVar(&cfg.PowerContextProxyEnabled, "powercontext-proxy-enabled", cfg.PowerContextProxyEnabled, "mount the exact PowerContext internal proxy (env "+EnvPowerContextProxy+")")
	fs.BoolVar(&cfg.PowerContextRequireActor, "powercontext-require-actor", cfg.PowerContextRequireActor, "require X-AT-Actor-* for PowerContext scope (env "+EnvPowerContextActor+")")
	fs.StringVar(&cfg.PowerContextDir, "powercontext-dir", cfg.PowerContextDir, "PowerContext module directory (env "+EnvPowerContextDir+")")
	fs.StringVar(&cfg.PowerContextPython, "powercontext-python", cfg.PowerContextPython, "absolute PowerContext Python (env "+EnvPowerContextPython+")")
	fs.StringVar(&cfg.PowerContextSocket, "powercontext-socket", cfg.PowerContextSocket, "absolute PowerContext UDS (env "+EnvPowerContextSocket+")")
=======
	fs.StringVar(&cfg.ResDSN, "res-dsn", cfg.ResDSN, "MySQL DSN for the res schema, required (env "+EnvResDSN+")")
	fs.StringVar(&cfg.OpsDSN, "ops-dsn", cfg.OpsDSN, "MySQL DSN for the ops schema, required (env "+EnvOpsDSN+")")
	fs.StringVar(&cfg.ControllerURL, "controller-url", cfg.ControllerURL, "controller internal API base URL (env "+EnvControllerURL+")")
	fs.StringVar(&cfg.InternalToken, "internal-token", cfg.InternalToken, "service<->controller shared secret (env "+EnvInternalToken+")")
	fs.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "log level: debug|info|warn|error (env "+EnvLogLevel+")")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", cfg.ShutdownTimeout, "graceful shutdown deadline (env "+EnvShutdownTimeout+")")
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)

	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	// Flags explicitly set on the command line win over the environment.
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	if v, ok := envIfNotSet(explicit, "listen-addr", EnvListenAddr); ok {
		cfg.ListenAddr = v
	}
	if v, ok := envIfNotSet(explicit, "uds", EnvUDS); ok {
		cfg.UDS = v
	}
<<<<<<< HEAD
	if v, ok := envIfNotSet(explicit, "enabled", EnvEnabled); ok {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			cfg.Enabled = true
		case "0", "false", "no", "off":
			cfg.Enabled = false
		default:
			return nil, fmt.Errorf("%s=%q: must be a boolean (true|false|1|0)", EnvEnabled, v)
		}
	}
	if v, ok := envIfNotSet(explicit, "service-id", EnvServiceID); ok {
		cfg.ServiceID = v
	}
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	if v, ok := envIfNotSet(explicit, "res-dsn", EnvResDSN); ok {
		cfg.ResDSN = v
	}
	if v, ok := envIfNotSet(explicit, "ops-dsn", EnvOpsDSN); ok {
		cfg.OpsDSN = v
	}
<<<<<<< HEAD
	if v, ok := envIfNotSet(explicit, "work-dsn", EnvWorkDSN); ok {
		cfg.WorkDSN = v
	}
	if v, ok := envIfNotSet(explicit, "cfg-dsn", EnvCfgDSN); ok {
		cfg.CfgDSN = v
	}
	if v, ok := envIfNotSet(explicit, "claims-secret", EnvClaimsSecret); ok {
		cfg.ClaimsSecret = v
	}
	if v, ok := envIfNotSet(explicit, "claims-secret-previous", EnvClaimsSecretPrevious); ok {
		cfg.ClaimsSecretPrevious = v
	}
	if v, ok := envIfNotSet(explicit, "claims-audience", EnvClaimsAudience); ok {
		cfg.ClaimsAudience = v
	}
	if v, ok := envIfNotSet(explicit, "claims-v0-disabled", EnvClaimsV0Disabled); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvClaimsV0Disabled, v, err)
		}
		cfg.ClaimsV0Disabled = b
	}
	if v, ok := envIfNotSet(explicit, "mem-dsn", EnvMemDSN); ok {
		cfg.MemDSN = v
	}
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	if v, ok := envIfNotSet(explicit, "controller-url", EnvControllerURL); ok {
		cfg.ControllerURL = v
	}
	if v, ok := envIfNotSet(explicit, "internal-token", EnvInternalToken); ok {
		cfg.InternalToken = v
	}
<<<<<<< HEAD
	if v, ok := envIfNotSet(explicit, "default-worker-runtime", EnvDefaultWorkerRuntime); ok {
		cfg.DefaultWorkerRuntime = v
	}
	if v, ok := envIfNotSet(explicit, "default-model", EnvDefaultModel); ok {
		cfg.DefaultModel = v
	}
	if v, ok := envIfNotSet(explicit, "read-through", EnvReadThrough); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvReadThrough, v, err)
		}
		cfg.ReadThrough = b
	}
	if v, ok := envIfNotSet(explicit, "outbox-interval", EnvOutboxInterval); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvOutboxInterval, v, err)
		}
		cfg.OutboxInterval = d
	}
	if v, ok := envIfNotSet(explicit, "scheduler-enabled", EnvSchedulerEnabled); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvSchedulerEnabled, v, err)
		}
		cfg.SchedulerEnabled = b
	}
	if v, ok := envIfNotSet(explicit, "scheduler-interval", EnvSchedulerInterval); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvSchedulerInterval, v, err)
		}
		cfg.SchedulerInterval = d
	}
	if v, ok := envIfNotSet(explicit, "scheduler-grace", EnvSchedulerGrace); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvSchedulerGrace, v, err)
		}
		cfg.SchedulerGrace = d
	}
	if v, ok := envIfNotSet(explicit, "modules-enabled", EnvModulesEnabled); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvModulesEnabled, v, err)
		}
		cfg.ModulesEnabled = b
	}
	if v, ok := envIfNotSet(explicit, "modules-dir", EnvModulesDir); ok {
		cfg.ModulesDir = v
	}
	if v, ok := envIfNotSet(explicit, "modules-trusted-key", EnvModulesTrustedKey); ok {
		cfg.ModulesTrustedKey = v
	}
	if v, ok := envIfNotSet(explicit, "modules-channels", EnvModulesChannels); ok {
		cfg.ModulesChannelsRaw = v
	}
	if v, ok := envIfNotSet(explicit, "notify-default-channel", EnvNotifyChannel); ok {
		cfg.NotifyDefaultChannel = v
	}
	if v, ok := envIfNotSet(explicit, "notify-default-target", EnvNotifyTarget); ok {
		cfg.NotifyDefaultTarget = v
	}
	if v, ok := envIfNotSet(explicit, "taskforge-supervised", EnvTaskForgeSupervised); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvTaskForgeSupervised, v, err)
		}
		cfg.TaskForgeSupervised = b
	}
	if v, ok := envIfNotSet(explicit, "taskforge-bin", EnvTaskForgeBin); ok {
		cfg.TaskForgeBin = v
	}
	if v, ok := envIfNotSet(explicit, "module-socket-dir", EnvModuleSocketDir); ok {
		cfg.ModuleSocketDir = v
	}
	if v, ok := envIfNotSet(explicit, "protocol-enforce", EnvProtocolEnforce); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvProtocolEnforce, v, err)
		}
		cfg.ProtocolEnforce = b
	}
	for _, ch := range strings.Split(cfg.ModulesChannelsRaw, ",") {
		if ch = strings.TrimSpace(ch); ch != "" {
			cfg.ModulesChannels = append(cfg.ModulesChannels, ch)
		}
	}
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	if v, ok := envIfNotSet(explicit, "log-level", EnvLogLevel); ok {
		cfg.LogLevel = v
	}
	if v, ok := envIfNotSet(explicit, "shutdown-timeout", EnvShutdownTimeout); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("%s=%q: %w", EnvShutdownTimeout, v, err)
		}
		cfg.ShutdownTimeout = d
	}
<<<<<<< HEAD
	if v, ok := envIfNotSet(explicit, "powercontext-enabled", EnvPowerContextEnabled); ok {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			cfg.PowerContextEnabled = true
		case "0", "false", "no", "off":
			cfg.PowerContextEnabled = false
		default:
			return nil, fmt.Errorf("%s=%q: must be a boolean (true|false|1|0)", EnvPowerContextEnabled, v)
		}
	}
	if v, ok := envIfNotSet(explicit, "powercontext-proxy-enabled", EnvPowerContextProxy); ok {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			cfg.PowerContextProxyEnabled = true
		case "0", "false", "no", "off":
			cfg.PowerContextProxyEnabled = false
		default:
			return nil, fmt.Errorf("%s=%q: must be a boolean (true|false|1|0)", EnvPowerContextProxy, v)
		}
	}
	if v, ok := envIfNotSet(explicit, "powercontext-require-actor", EnvPowerContextActor); ok {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			cfg.PowerContextRequireActor = true
		case "0", "false", "no", "off":
			cfg.PowerContextRequireActor = false
		default:
			return nil, fmt.Errorf("%s=%q: must be a boolean (true|false|1|0)", EnvPowerContextActor, v)
		}
	}
	if v, ok := envIfNotSet(explicit, "powercontext-dir", EnvPowerContextDir); ok {
		cfg.PowerContextDir = v
	}
	if v, ok := envIfNotSet(explicit, "powercontext-python", EnvPowerContextPython); ok {
		cfg.PowerContextPython = v
	}
	if v, ok := envIfNotSet(explicit, "powercontext-socket", EnvPowerContextSocket); ok {
		cfg.PowerContextSocket = v
	}
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)

	return cfg, nil
}

// envIfNotSet returns the environment value unless the matching flag was set
// explicitly. An empty variable is treated as unset.
func envIfNotSet(explicit map[string]bool, flagName, envName string) (string, bool) {
	if explicit[flagName] {
		return "", false
	}
	v, ok := os.LookupEnv(envName)
	return v, ok && v != ""
}

// Validate checks the resolved configuration. main prints the error to
// stderr and exits 2.
<<<<<<< HEAD
//
// Disabled mode (G1 mode 1) needs no database or controller: the process
// exits 0 before touching either, so only the log level and shutdown
// timeout are validated. Enabled mode requires DSNs plus the controller
// connection (dual mode).
func (c *Config) Validate() error {
	if c.Enabled {
		var missing []string
		if c.ResDSN == "" {
			missing = append(missing, EnvResDSN)
		}
		if c.OpsDSN == "" {
			missing = append(missing, EnvOpsDSN)
		}
		if len(missing) > 0 {
			return fmt.Errorf("database DSN is required: %s", strings.Join(missing, ", "))
		}
		if c.ControllerURL == "" {
			return fmt.Errorf("controller URL is required: %s", EnvControllerURL)
		}
		if c.InternalToken == "" {
			return fmt.Errorf("internal token is required: %s", EnvInternalToken)
		}
	}
	if (c.WorkDSN != "" || c.CfgDSN != "") && c.ClaimsSecret == "" {
		return fmt.Errorf("claims secret is required with a work/cfg DSN: %s", EnvClaimsSecret)
=======
func (c *Config) Validate() error {
	var missing []string
	if c.ResDSN == "" {
		missing = append(missing, EnvResDSN)
	}
	if c.OpsDSN == "" {
		missing = append(missing, EnvOpsDSN)
	}
	if len(missing) > 0 {
		return fmt.Errorf("database DSN is required: %s", strings.Join(missing, ", "))
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("invalid log level %q (want debug|info|warn|error)", c.LogLevel)
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown timeout must be positive, got %s", c.ShutdownTimeout)
	}
<<<<<<< HEAD
	if c.PowerContextProxyEnabled && !c.PowerContextEnabled {
		return fmt.Errorf("%s requires %s", EnvPowerContextProxy, EnvPowerContextEnabled)
	}
	if c.PowerContextRequireActor && !c.PowerContextProxyEnabled {
		return fmt.Errorf("%s requires %s", EnvPowerContextActor, EnvPowerContextProxy)
	}
	if c.PowerContextEnabled {
		if c.PowerContextDir == "" || c.PowerContextPython == "" || c.PowerContextSocket == "" {
			return fmt.Errorf("PowerContext requires %s, %s and %s", EnvPowerContextDir, EnvPowerContextPython, EnvPowerContextSocket)
		}
	}
=======
>>>>>>> a51a00b33 (feat(service): config 双 DSN 必填(flag>env>default) 与 db 双池/Health)
	return nil
}
