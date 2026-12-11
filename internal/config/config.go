// Package config reads the settings of agentgateway-portal from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
)

// Config is the configuration of agentgateway-portal.
type Config struct {
	ListenAddr string
	LogFormat  string
}

// Load reads the configuration through getenv and checks it.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		ListenAddr: valueOr(getenv("LISTEN_ADDR"), ":8080"),
		LogFormat:  valueOr(getenv("LOG_FORMAT"), "json"),
	}

	var errs []error

	if err := checkAddr(cfg.ListenAddr); err != nil {
		errs = append(errs, fmt.Errorf("LISTEN_ADDR: %w", err))
	}

	if cfg.LogFormat != "json" && cfg.LogFormat != "text" {
		errs = append(errs, errors.New("LOG_FORMAT must be json or text"))
	}

	if err := errors.Join(errs...); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}

	return cfg, nil
}

func valueOr(v, fallback string) string {
	if v == "" {
		return fallback
	}

	return v
}

func checkAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("must be host:port: %w", err)
	}

	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("port must be a number from 1 to 65535")
	}

	return nil
}
