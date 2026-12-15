// Package workflows hosts explicitly registered durable Temporal workflows.
package workflows

import (
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultTaskQueue          = "rill-workflows-v1"
	DefaultProductionDeadline = 6 * time.Hour
	DefaultWorkerStopTimeout  = 12 * time.Minute
)

type Config struct {
	Enabled              bool
	Address              string
	Namespace            string
	TaskQueue            string
	APIKey               string
	TLS                  bool
	AllowInsecurePrivate bool
	ProductionDeadline   time.Duration
	// WorkerStopTimeout is supplied by the application's shared drain bound.
	WorkerStopTimeout time.Duration
}

// ConfigFromEnv validates local configuration without contacting Temporal.
// Loopback self-hosted services may use plaintext; remote services require TLS
// unless FINALFM_TEMPORAL_ALLOW_INSECURE_PRIVATE explicitly opts in for a
// private-network/container endpoint without API keys.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		Address:   strings.TrimSpace(os.Getenv("FINALFM_TEMPORAL_ADDRESS")),
		Namespace: strings.TrimSpace(os.Getenv("FINALFM_TEMPORAL_NAMESPACE")),
		TaskQueue: strings.TrimSpace(os.Getenv("FINALFM_TEMPORAL_TASK_QUEUE")),
		APIKey:    os.Getenv("FINALFM_TEMPORAL_API_KEY"),
	}
	var err error
	if cfg.Enabled, err = envBool("FINALFM_TEMPORAL_ENABLED", false); err != nil {
		return Config{}, err
	}
	if cfg.AllowInsecurePrivate, err = envBool("FINALFM_TEMPORAL_ALLOW_INSECURE_PRIVATE", false); err != nil {
		return Config{}, err
	}
	defaultTLS := cfg.APIKey != "" || (cfg.Address != "" && !loopbackAddress(cfg.Address))
	if cfg.TLS, err = envBool("FINALFM_TEMPORAL_TLS", defaultTLS); err != nil {
		return Config{}, err
	}
	if value := strings.TrimSpace(os.Getenv("FINALFM_TEMPORAL_PRODUCTION_DEADLINE")); value != "" {
		cfg.ProductionDeadline, err = time.ParseDuration(value)
		if err != nil || cfg.ProductionDeadline <= 0 {
			return Config{}, errors.New("FINALFM_TEMPORAL_PRODUCTION_DEADLINE must be a positive duration")
		}
	}
	cfg = cfg.withDefaults()
	return cfg, cfg.Validate()
}

func envBool(name string, fallback bool) (bool, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, errors.New(name + " must be a boolean")
	}
	return parsed, nil
}

func (c Config) withDefaults() Config {
	if c.TaskQueue == "" {
		c.TaskQueue = DefaultTaskQueue
	}
	if c.ProductionDeadline == 0 {
		c.ProductionDeadline = DefaultProductionDeadline
	}
	if c.WorkerStopTimeout == 0 {
		c.WorkerStopTimeout = DefaultWorkerStopTimeout
	}
	return c
}

func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.ProductionDeadline < 0 {
		return errors.New("FINALFM_TEMPORAL_PRODUCTION_DEADLINE must be a positive duration")
	}
	if c.WorkerStopTimeout < 0 {
		return errors.New("workflow worker stop timeout must be positive")
	}
	host, portText, err := net.SplitHostPort(c.Address)
	port, portErr := strconv.Atoi(portText)
	if err != nil || portErr != nil || port < 1 || port > 65535 || host == "" || strings.ContainsAny(host, " \t\r\n/@?#") {
		return errors.New("FINALFM_TEMPORAL_ADDRESS must contain a hostname and numeric port")
	}
	if strings.TrimSpace(c.Namespace) == "" || strings.ContainsAny(c.Namespace, "\r\n\t") {
		return errors.New("FINALFM_TEMPORAL_NAMESPACE is required and must be one line")
	}
	if strings.ContainsAny(c.TaskQueue, "\r\n\t") {
		return errors.New("FINALFM_TEMPORAL_TASK_QUEUE must be one line")
	}
	if strings.ContainsAny(c.APIKey, "\r\n") {
		return errors.New("FINALFM_TEMPORAL_API_KEY must be one line")
	}
	if !c.TLS {
		if c.APIKey != "" {
			return errors.New("FINALFM_TEMPORAL_TLS must be enabled for remote services or API keys")
		}
		if !loopbackAddress(c.Address) && !(c.AllowInsecurePrivate && privateNetworkAddress(c.Address)) {
			return errors.New("FINALFM_TEMPORAL_TLS must be enabled for remote services or API keys")
		}
	}
	return nil
}

func loopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// privateNetworkAddress reports whether address targets loopback, an RFC 1918 /
// ULA private IP literal, or an internal container/LAN hostname (single-label
// service name such as "temporal", or *.internal / *.local).
func privateNetworkAddress(address string) bool {
	if loopbackAddress(address) {
		return true
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate()
	}
	trimmed := strings.ToLower(strings.TrimSuffix(host, "."))
	if trimmed == "" {
		return false
	}
	return !strings.Contains(trimmed, ".") || strings.HasSuffix(trimmed, ".internal") || strings.HasSuffix(trimmed, ".local")
}
