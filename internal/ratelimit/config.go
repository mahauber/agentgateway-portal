// Package ratelimit speaks to envoyproxy/ratelimit, the rate limit service behind agentgateway's
// global rate limits: it builds the service's configuration of one domain with monthly limits,
// checks it as the service would, encodes it as a file of a bounded size, and asks the service for
// the limit that applies to a descriptor without counting.
package ratelimit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

// MaxFileBytes is the largest file File writes: a ConfigMap holds at most 1 MiB in all.
const MaxFileBytes = 900_000

// MaxUnits is the largest limit the service takes: requests_per_unit is a uint32.
const MaxUnits = math.MaxUint32

// Entry is one entry of a descriptor. An empty Value in a configuration path stands for any value:
// one counter per distinct value.
type Entry struct {
	Key   string
	Value string
}

type node struct {
	entry    Entry
	limit    *uint32
	children map[string]*node
}

func (n *node) child(e Entry) (*node, error) {
	k := finalKey(e)
	if c, ok := n.children[k]; ok {
		if c.entry != e {
			return nil, fmt.Errorf("ratelimit: %s and %s share the key %q on one level", describe(c.entry), describe(e), k)
		}

		return c, nil
	}

	if n.children == nil {
		n.children = map[string]*node{}
	}

	c := &node{entry: e}
	n.children[k] = c

	return c, nil
}

// Config is the configuration of one domain with monthly limits. Its zero value is not usable; use
// New.
type Config struct {
	domain string
	root   node
}

// New returns an empty configuration of domain.
func New(domain string) *Config {
	return &Config{domain: domain}
}

// Domain is the configuration's domain.
func (c *Config) Domain() string { return c.domain }

// Add sets the monthly limit of path. It refuses an empty path, an entry without a key, a value
// with a wildcard, a path whose limit is already set and an entry whose composite key, the key or
// the key and value joined by an underscore as the service builds it, another entry on the same
// level already has.
func (c *Config) Add(path []Entry, units uint32) error {
	if len(path) == 0 {
		return errors.New("ratelimit: empty path")
	}

	n := &c.root

	for _, e := range path {
		switch {
		case e.Key == "":
			return errors.New("ratelimit: entry without a key")
		case strings.Contains(e.Key, "*") || strings.Contains(e.Value, "*"):
			return fmt.Errorf("ratelimit: %s holds a wildcard", describe(e))
		}

		next, err := n.child(e)
		if err != nil {
			return err
		}

		n = next
	}

	if n.limit != nil {
		return fmt.Errorf("ratelimit: the limit of %s is set twice", describePath(path))
	}

	n.limit = &units

	return nil
}

// InheritOpen copies, on every level, what an entry without a value holds into each entry of the
// same key with a value, where that entry holds nothing of its own: the limit and the entries
// below. The service looks below the entry with the value only, so without this a value with a
// limit of its own would lose the limits that the entry without a value sets for every value
// further down.
func (c *Config) InheritOpen() error {
	return inherit(&c.root)
}

func inherit(n *node) error {
	for _, open := range n.children {
		if open.entry.Value != "" {
			continue
		}

		for _, valued := range n.children {
			if valued.entry.Key == open.entry.Key && valued.entry.Value != "" {
				if err := merge(valued, open); err != nil {
					return err
				}
			}
		}
	}

	for _, c := range n.children {
		if err := inherit(c); err != nil {
			return err
		}
	}

	return nil
}

func merge(dst, src *node) error {
	if dst.limit == nil && src.limit != nil {
		units := *src.limit
		dst.limit = &units
	}

	for _, sc := range src.children {
		dc, err := dst.child(sc.entry)
		if err != nil {
			return err
		}

		if err := merge(dc, sc); err != nil {
			return err
		}
	}

	return nil
}

// Lookup returns the limit the service applies to a descriptor with entries, as the service
// matches it: on each level the key and value first, then the key alone. It reports false when no
// limit applies.
func (c *Config) Lookup(entries []Entry) (uint32, bool) {
	n := &c.root

	for _, e := range entries {
		next, ok := n.children[e.Key+"_"+e.Value]
		if !ok || e.Value == "" {
			next, ok = n.children[e.Key]
		}

		if !ok {
			return 0, false
		}

		n = next
	}

	if n == &c.root || n.limit == nil {
		return 0, false
	}

	return *n.limit, true
}

type yamlLimit struct {
	Unit            string `json:"unit"`
	RequestsPerUnit uint32 `json:"requests_per_unit"`
}

type yamlDescriptor struct {
	Key         string           `json:"key"`
	Value       string           `json:"value,omitempty"`
	RateLimit   *yamlLimit       `json:"rate_limit,omitempty"`
	Descriptors []yamlDescriptor `json:"descriptors,omitempty"`
}

type yamlRoot struct {
	Domain      string           `json:"domain"`
	Descriptors []yamlDescriptor `json:"descriptors"`
}

// File encodes the configuration as JSON, which the service reads as YAML. It refuses a file larger
// than MaxFileBytes.
func (c *Config) File() ([]byte, error) {
	root := yamlRoot{Domain: c.domain, Descriptors: []yamlDescriptor{}}
	for _, n := range sorted(c.root.children) {
		root.Descriptors = append(root.Descriptors, n.yaml())
	}

	b, err := encode(root)
	if err != nil {
		return nil, err
	}

	if len(b) > MaxFileBytes {
		return nil, fmt.Errorf("ratelimit: the configuration holds %d bytes, more than %d", len(b), MaxFileBytes)
	}

	return b, nil
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("ratelimit: encode: %w", err)
	}

	return buf.Bytes(), nil
}

func (n *node) yaml() yamlDescriptor {
	d := yamlDescriptor{Key: n.entry.Key, Value: n.entry.Value}
	if n.limit != nil {
		d.RateLimit = &yamlLimit{Unit: "month", RequestsPerUnit: *n.limit}
	}

	for _, c := range sorted(n.children) {
		d.Descriptors = append(d.Descriptors, c.yaml())
	}

	return d
}

func sorted(m map[string]*node) []*node {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	out := make([]*node, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}

	return out
}

func finalKey(e Entry) string {
	if e.Value == "" {
		return e.Key
	}

	return e.Key + "_" + e.Value
}

func describe(e Entry) string {
	if e.Value == "" {
		return fmt.Sprintf("%q (any value)", e.Key)
	}

	return fmt.Sprintf("%q = %q", e.Key, e.Value)
}

func describePath(path []Entry) string {
	parts := make([]string, 0, len(path))
	for _, e := range path {
		parts = append(parts, describe(e))
	}

	return strings.Join(parts, ", ")
}

// Parse reads a configuration that File wrote; empty data is an empty configuration without a
// domain.
func Parse(data []byte) (*Config, error) {
	var root yamlRoot
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return nil, fmt.Errorf("ratelimit: parse: %w", err)
		}
	}

	c := New(root.Domain)
	if err := c.root.load(root.Descriptors); err != nil {
		return nil, err
	}

	return c, nil
}

func (n *node) load(list []yamlDescriptor) error {
	for _, d := range list {
		c, err := n.child(Entry{Key: d.Key, Value: d.Value})
		if err != nil {
			return err
		}

		if d.RateLimit != nil {
			units := d.RateLimit.RequestsPerUnit
			c.limit = &units
		}

		if err := c.load(d.Descriptors); err != nil {
			return err
		}
	}

	return nil
}

// Values returns, below the entries of path matched as Lookup matches them, the values that
// entries of key have, sorted; none when path leads nowhere.
func (c *Config) Values(path []Entry, key string) []string {
	n := &c.root

	for _, e := range path {
		next, ok := n.children[e.Key+"_"+e.Value]
		if !ok || e.Value == "" {
			next, ok = n.children[e.Key]
		}

		if !ok {
			return nil
		}

		n = next
	}

	var out []string

	for _, child := range n.children {
		if child.entry.Key == key && child.entry.Value != "" {
			out = append(out, child.entry.Value)
		}
	}

	slices.Sort(out)

	return out
}
