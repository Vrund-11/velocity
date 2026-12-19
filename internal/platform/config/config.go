package config

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// Loader collects environment configuration errors and exposes typed readers.
type Loader struct {
	errs []string
}

// New creates a configuration Loader.
func New() *Loader {
	return &Loader{}
}

// Err returns all accumulated missing or invalid env errors combined, or nil.
func (l *Loader) Err() error {
	if len(l.errs) == 0 {
		return nil
	}
	return fmt.Errorf("config validation failed:\n  - %s", strings.Join(l.errs, "\n  - "))
}

// String reads an env variable or returns def when unset/empty.
func (l *Loader) String(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// Required reads a required non-empty env variable, recording an error if missing.
func (l *Loader) Required(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		l.errs = append(l.errs, fmt.Sprintf("%s is required", key))
	}
	return v
}

// OneOf validates an env variable against allowed values (falling back to def if empty).
func (l *Loader) OneOf(key, def string, allowed ...string) string {
	v := l.String(key, def)
	if !slices.Contains(allowed, v) {
		l.errs = append(l.errs, fmt.Sprintf("%s=%q must be one of [%s]", key, v, strings.Join(allowed, ", ")))
		return def
	}
	return v
}

// Parse reads an env variable (or uses def if unset) and converts it via fn.
func Parse[T any](l *Loader, key string, def T, fn func(string) (T, error)) T {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	val, err := fn(raw)
	if err != nil {
		l.errs = append(l.errs, fmt.Sprintf("%s=%q invalid: %v", key, raw, err))
		return def
	}
	return val
}
