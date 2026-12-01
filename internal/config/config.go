package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/zinin/atlctl/internal/output"
)

var profileNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Profile groups a Jira and/or Confluence instance with optional directory bindings.
type Profile struct {
	Description string
	Jira        string
	Confluence  string
	Paths       []string
}

// Instance holds connection settings and credentials for a single server URL.
type Instance struct {
	Token    Secret
	ReadOnly bool
	CAFile   string
	Insecure bool
	Aliases  []string
}

// Config is the in-memory representation of atlctl's config.yaml.
type Config struct {
	Version        int
	DefaultProfile string
	Profiles       map[string]Profile
	ProfileOrder   []string
	Instances      map[string]Instance
	InstanceOrder  []string
	Path           string
	doc            *yaml.Node
}

type rawConfig struct {
	Version        int                    `yaml:"version"`
	DefaultProfile string                 `yaml:"default_profile"`
	Profiles       map[string]rawProfile  `yaml:"profiles"`
	Instances      map[string]rawInstance `yaml:"instances"`
}

type rawProfile struct {
	Description string   `yaml:"description"`
	Jira        string   `yaml:"jira"`
	Confluence  string   `yaml:"confluence"`
	Paths       []string `yaml:"paths"`
}

type rawInstance struct {
	Token    string   `yaml:"token"`
	ReadOnly bool     `yaml:"read_only"`
	CAFile   string   `yaml:"ca_file"`
	Insecure bool     `yaml:"insecure"`
	Aliases  []string `yaml:"aliases"`
}

// IsValidProfileName checks profile naming constraints (§7.2).
func IsValidProfileName(name string) bool {
	return profileNameRe.MatchString(name)
}

// Empty returns a new valid empty Config bound to path.
func Empty(path string) *Config {
	return &Config{
		Version:   1,
		Profiles:  map[string]Profile{},
		Instances: map[string]Instance{},
		Path:      path,
	}
}

// LoadFromEnv checks for ATLCTL_URL + ATLCTL_TOKEN (+ ATLCTL_PRODUCT) single-shot override (§7.6).
func LoadFromEnv(lookupEnv func(string) (string, bool)) (*Config, bool, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	rawURL, _ := lookupEnv("ATLCTL_URL")
	rawTok, _ := lookupEnv("ATLCTL_TOKEN")
	rawProd, _ := lookupEnv("ATLCTL_PRODUCT")
	rawURL = strings.TrimSpace(rawURL)
	rawTok = strings.TrimSpace(rawTok)
	rawProd = strings.ToLower(strings.TrimSpace(rawProd))
	if rawURL == "" && rawTok == "" && rawProd == "" {
		return nil, false, nil
	}
	if rawURL == "" || rawTok == "" {
		return nil, true, output.NewError(output.ExitConfig, "invalid_env_config",
			"ATLCTL_URL and ATLCTL_TOKEN must both be set for env-based configuration",
			"set ATLCTL_URL, ATLCTL_TOKEN, and ATLCTL_PRODUCT=jira|confluence")
	}
	normURL, err := NormalizeURL(rawURL)
	if err != nil {
		return nil, true, output.WrapError(output.ExitConfig, "invalid_env_config", err.Error(), "", err)
	}
	if rawProd != "jira" && rawProd != "confluence" {
		return nil, true, output.NewError(output.ExitConfig, "invalid_env_config",
			fmt.Sprintf("invalid ATLCTL_PRODUCT %q", rawProd),
			"set ATLCTL_PRODUCT=jira or ATLCTL_PRODUCT=confluence")
	}
	prof := Profile{Description: "Ephemeral environment profile"}
	if rawProd == "jira" {
		prof.Jira = normURL
	} else {
		prof.Confluence = normURL
	}
	cfg := &Config{
		Version:        1,
		DefaultProfile: "env",
		Profiles:       map[string]Profile{"env": prof},
		ProfileOrder:   []string{"env"},
		Instances:      map[string]Instance{normURL: {Token: NewSecret(rawTok)}},
		InstanceOrder:  []string{normURL},
	}
	return cfg, true, nil
}

// Load reads, checks permissions on, and validates config.yaml at path.
func Load(path string) (*Config, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, output.NewError(
				output.ExitConfig,
				"no_config",
				fmt.Sprintf("no config found at %s", path),
				"no config; ask the user to create a profile: atlctl profile add NAME --jira URL --confluence URL",
			)
		}
		return nil, output.WrapError(output.ExitConfig, "config_read_error", fmt.Sprintf("stat config %s: %v", path, err), "", err)
	}
	if err := CheckFilePermissions(path); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, output.WrapError(output.ExitConfig, "config_read_error", fmt.Sprintf("read config %s: %v", path, err), "", err)
	}
	return parseConfigBytes(data, path)
}

// LoadOrEmpty loads path if it exists or returns an empty Config bound to path.
func LoadOrEmpty(path string) (*Config, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Empty(path), nil
		}
		return nil, output.WrapError(output.ExitConfig, "config_read_error", fmt.Sprintf("stat config %s: %v", path, err), "", err)
	}
	return Load(path)
}

func parseConfigBytes(data []byte, path string) (*Config, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, output.WrapError(output.ExitConfig, "config_parse_error", fmt.Sprintf("parse %s: %v", path, err), "", err)
	}

	var rc rawConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&rc); err != nil && !errors.Is(err, io.EOF) {
		return nil, output.WrapError(output.ExitConfig, "config_schema_error", fmt.Sprintf("invalid config %s: %v", path, err), "", err)
	}

	cfg := &Config{
		Version:        rc.Version,
		DefaultProfile: rc.DefaultProfile,
		Profiles:       make(map[string]Profile, len(rc.Profiles)),
		Instances:      make(map[string]Instance, len(rc.Instances)),
		Path:           path,
		doc:            &doc,
	}

	// Preserve YAML mapping order for profiles and instances.
	if root := rootMapping(&doc); root != nil {
		if pNode := findMapValue(root, "profiles"); pNode != nil && pNode.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(pNode.Content); i += 2 {
				cfg.ProfileOrder = append(cfg.ProfileOrder, pNode.Content[i].Value)
			}
		}
		if iNode := findMapValue(root, "instances"); iNode != nil && iNode.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(iNode.Content); i += 2 {
				norm, err := NormalizeURL(iNode.Content[i].Value)
				if err != nil {
					return nil, output.WrapError(output.ExitConfig, "config_schema_error",
						fmt.Sprintf("invalid instance URL %q: %v", iNode.Content[i].Value, err), "", err)
				}
				if !slices.Contains(cfg.InstanceOrder, norm) {
					cfg.InstanceOrder = append(cfg.InstanceOrder, norm)
				}
			}
		}
	}

	for name, rp := range rc.Profiles {
		var jiraURL, confURL string
		var err error
		if strings.TrimSpace(rp.Jira) != "" {
			jiraURL, err = NormalizeURL(rp.Jira)
			if err != nil {
				return nil, output.WrapError(output.ExitConfig, "config_schema_error",
					fmt.Sprintf("profile %q jira URL: %v", name, err), "", err)
			}
		}
		if strings.TrimSpace(rp.Confluence) != "" {
			confURL, err = NormalizeURL(rp.Confluence)
			if err != nil {
				return nil, output.WrapError(output.ExitConfig, "config_schema_error",
					fmt.Sprintf("profile %q confluence URL: %v", name, err), "", err)
			}
		}
		cfg.Profiles[name] = Profile{
			Description: rp.Description,
			Jira:        jiraURL,
			Confluence:  confURL,
			Paths:       append([]string(nil), rp.Paths...),
		}
	}

	for rawKey, ri := range rc.Instances {
		normKey, err := NormalizeURL(rawKey)
		if err != nil {
			return nil, output.WrapError(output.ExitConfig, "config_schema_error",
				fmt.Sprintf("instance %q: %v", rawKey, err), "", err)
		}
		if _, dup := cfg.Instances[normKey]; dup {
			return nil, output.NewError(output.ExitConfig, "config_schema_error",
				fmt.Sprintf("duplicate instance after URL normalization: %s", normKey), "")
		}
		aliases := make([]string, 0, len(ri.Aliases))
		for _, a := range ri.Aliases {
			na, err := NormalizeURL(a)
			if err != nil {
				return nil, output.WrapError(output.ExitConfig, "config_schema_error",
					fmt.Sprintf("instance %q alias %q: %v", normKey, a, err), "", err)
			}
			aliases = append(aliases, na)
		}
		cfg.Instances[normKey] = Instance{
			Token:    NewSecret(ri.Token),
			ReadOnly: ri.ReadOnly,
			CAFile:   ri.CAFile,
			Insecure: ri.Insecure,
			Aliases:  aliases,
		}
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate verifies all schema invariants from §7.2.
func (c *Config) Validate() error {
	if c.Version != 1 {
		return output.NewError(output.ExitConfig, "config_schema_error",
			fmt.Sprintf("unsupported config version %d (expected 1)", c.Version), "")
	}
	if c.DefaultProfile != "" {
		if _, ok := c.Profiles[c.DefaultProfile]; !ok {
			return output.NewError(output.ExitConfig, "config_schema_error",
				fmt.Sprintf("default_profile %q does not exist in profiles", c.DefaultProfile), "")
		}
	}
	seenPaths := map[string]string{}
	for name, p := range c.Profiles {
		if !IsValidProfileName(name) {
			return output.NewError(output.ExitConfig, "config_schema_error",
				fmt.Sprintf("invalid profile name %q (must match %s)", name, profileNameRe.String()), "")
		}
		if p.Jira == "" && p.Confluence == "" {
			return output.NewError(output.ExitConfig, "config_schema_error",
				fmt.Sprintf("profile %q must define at least one of jira or confluence", name), "")
		}
		for _, rawPath := range p.Paths {
			normPath, err := canonicalConfigPath(rawPath)
			if err != nil {
				return output.WrapError(output.ExitConfig, "config_schema_error",
					fmt.Sprintf("profile %q path %q: %v", name, rawPath, err), "", err)
			}
			if other, exists := seenPaths[normPath]; exists && other != name {
				return output.NewError(output.ExitConfig, "config_schema_error",
					fmt.Sprintf("path %q is configured in both profiles %q and %q", rawPath, other, name), "")
			}
			seenPaths[normPath] = name
		}
	}

	// Check instance and alias collisions across instances (scheme-agnostic per §7.2).
	type ownerEntry struct {
		instURL string
		addr    string
	}
	var allOwners []ownerEntry
	for _, u := range c.orderedInstances() {
		for _, prev := range allOwners {
			if SameHostIgnoreScheme(prev.addr, u) {
				return output.NewError(output.ExitConfig, "config_schema_error",
					fmt.Sprintf("instance %q conflicts with instance %s", u, prev.instURL), "")
			}
		}
		allOwners = append(allOwners, ownerEntry{instURL: u, addr: u})
	}
	for _, u := range c.orderedInstances() {
		inst := c.Instances[u]
		for _, alias := range inst.Aliases {
			for _, prev := range allOwners {
				if prev.instURL != u && SameHostIgnoreScheme(prev.addr, alias) {
					return output.NewError(output.ExitConfig, "config_schema_error",
						fmt.Sprintf("alias %q on %s conflicts with instance %s", alias, u, prev.instURL), "")
				}
			}
			allOwners = append(allOwners, ownerEntry{instURL: u, addr: alias})
		}
	}
	return nil
}

func canonicalConfigPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	exp, err := ExpandHome(trimmed)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(exp) {
		return "", fmt.Errorf("path %q must be absolute", raw)
	}
	cleaned := filepath.Clean(exp)
	if realPath, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = filepath.Clean(realPath)
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned, nil
}

func (c *Config) orderedProfiles() []string {
	seen := make(map[string]struct{}, len(c.Profiles))
	out := make([]string, 0, len(c.Profiles))
	for _, name := range c.ProfileOrder {
		if _, ok := c.Profiles[name]; ok {
			if _, dup := seen[name]; !dup {
				seen[name] = struct{}{}
				out = append(out, name)
			}
		}
	}
	var extras []string
	for name := range c.Profiles {
		if _, ok := seen[name]; !ok {
			extras = append(extras, name)
		}
	}
	slices.Sort(extras)
	return append(out, extras...)
}

func (c *Config) orderedInstances() []string {
	seen := make(map[string]struct{}, len(c.Instances))
	out := make([]string, 0, len(c.Instances))
	for _, u := range c.InstanceOrder {
		if _, ok := c.Instances[u]; ok {
			if _, dup := seen[u]; !dup {
				seen[u] = struct{}{}
				out = append(out, u)
			}
		}
	}
	var extras []string
	for u := range c.Instances {
		if _, ok := seen[u]; !ok {
			extras = append(extras, u)
		}
	}
	slices.Sort(extras)
	return append(out, extras...)
}

// OrderedProfiles returns profile names in stable file order.
func (c *Config) OrderedProfiles() []string {
	return c.orderedProfiles()
}

// OrderedInstances returns normalized instance URLs in stable file order.
func (c *Config) OrderedInstances() []string {
	return c.orderedInstances()
}

// Save atomically writes config.yaml preserving YAML comments and key order (§7.1).
func (c *Config) Save() error {
	if c.Path == "" {
		return output.NewError(output.ExitConfig, "config_save_error", "config has no file path", "")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	c.syncDoc()

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c.doc); err != nil {
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("encode config: %v", err), "", err)
	}
	if err := enc.Close(); err != nil {
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("encode config: %v", err), "", err)
	}

	dir := filepath.Dir(c.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("create config dir %s: %v", dir, err), "", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.yaml.tmp")
	if err != nil {
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("create temp config: %v", err), "", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("chmod temp config: %v", err), "", err)
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("write temp config: %v", err), "", err)
	}
	if err := tmp.Close(); err != nil {
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("close temp config: %v", err), "", err)
	}
	if err := os.Rename(tmpName, c.Path); err != nil {
		return output.WrapError(output.ExitConfig, "config_save_error", fmt.Sprintf("rename config %s: %v", c.Path, err), "", err)
	}
	cleanup = false
	return nil
}

// RedactedYAML renders the config as YAML with tokens replaced by <set> or <missing> (§11.2).
func (c *Config) RedactedYAML() (string, error) {
	clone := &Config{
		Version:        c.Version,
		DefaultProfile: c.DefaultProfile,
		Profiles:       c.Profiles,
		ProfileOrder:   c.orderedProfiles(),
		Instances:      make(map[string]Instance, len(c.Instances)),
		InstanceOrder:  c.orderedInstances(),
	}
	for u, inst := range c.Instances {
		redacted := inst
		if inst.Token.IsEmpty() {
			redacted.Token = NewSecret("<missing>")
		} else {
			redacted.Token = NewSecret("<set>")
		}
		clone.Instances[u] = redacted
	}
	clone.syncDoc()
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(clone.doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// EnsureInstance adds an empty instance entry if url is not yet present.
func (c *Config) EnsureInstance(rawURL string) (string, error) {
	norm, err := NormalizeURL(rawURL)
	if err != nil {
		return "", err
	}
	if _, ok := c.Instances[norm]; !ok {
		c.Instances[norm] = Instance{}
		if !slices.Contains(c.InstanceOrder, norm) {
			c.InstanceOrder = append(c.InstanceOrder, norm)
		}
	}
	return norm, nil
}

// --- Comment-preserving yaml.Node patching ---

func (c *Config) syncDoc() {
	if c.doc == nil || c.doc.Kind == 0 || len(c.doc.Content) == 0 {
		c.doc = &yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode, Tag: "!!map"},
			},
		}
	}
	root := rootMapping(c.doc)
	if root == nil {
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		c.doc.Content = []*yaml.Node{root}
	}

	setMapScalar(root, "version", fmt.Sprintf("%d", c.Version), "!!int")
	if c.DefaultProfile != "" {
		setMapScalar(root, "default_profile", c.DefaultProfile, "!!str")
	} else {
		deleteMapKey(root, "default_profile")
	}

	if len(c.Profiles) == 0 {
		deleteMapKey(root, "profiles")
	} else {
		pMap := ensureSubMap(root, "profiles")
		syncProfilesNode(pMap, c.orderedProfiles(), c.Profiles)
	}

	if len(c.Instances) == 0 {
		deleteMapKey(root, "instances")
	} else {
		iMap := ensureSubMap(root, "instances")
		syncInstancesNode(iMap, c.orderedInstances(), c.Instances)
	}
}

func syncProfilesNode(pMap *yaml.Node, order []string, profiles map[string]Profile) {
	keep := make(map[string]struct{}, len(profiles))
	for name := range profiles {
		keep[name] = struct{}{}
	}
	pruneMapKeys(pMap, func(k string) bool {
		_, ok := keep[k]
		return ok
	})
	for _, name := range order {
		p := profiles[name]
		node := ensureSubMap(pMap, name)
		merged := hasMergeKey(node)
		setStringField(node, "description", p.Description, merged)
		setStringField(node, "jira", p.Jira, merged)
		setStringField(node, "confluence", p.Confluence, merged)
		setStringSliceField(node, "paths", p.Paths, merged)
	}
}

func syncInstancesNode(iMap *yaml.Node, order []string, instances map[string]Instance) {
	// Normalize existing instance map keys so updates match normalized URLs.
	for i := 0; i+1 < len(iMap.Content); i += 2 {
		if norm, err := NormalizeURL(iMap.Content[i].Value); err == nil {
			iMap.Content[i].Value = norm
		}
	}
	keep := make(map[string]struct{}, len(instances))
	for u := range instances {
		keep[u] = struct{}{}
	}
	pruneMapKeys(iMap, func(k string) bool {
		_, ok := keep[k]
		return ok
	})
	for _, u := range order {
		inst := instances[u]
		node := ensureSubMap(iMap, u)
		merged := hasMergeKey(node)
		setStringField(node, "token", inst.Token.Value(), merged)
		if inst.ReadOnly {
			setMapScalar(node, "read_only", "true", "!!bool")
		} else if merged {
			setMapScalar(node, "read_only", "false", "!!bool")
		} else {
			// Preserve explicit false if already written, otherwise omit.
			if existing := findMapValue(node, "read_only"); existing != nil {
				existing.Value = "false"
			}
		}
		setStringField(node, "ca_file", inst.CAFile, merged)
		if inst.Insecure {
			setMapScalar(node, "insecure", "true", "!!bool")
		} else if merged {
			setMapScalar(node, "insecure", "false", "!!bool")
		} else if existing := findMapValue(node, "insecure"); existing != nil {
			existing.Value = "false"
		}
		setStringSliceField(node, "aliases", inst.Aliases, merged)
	}
}

func hasMergeKey(m *yaml.Node) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if k.Kind == yaml.ScalarNode && (k.Tag == "!!merge" || k.Value == "<<") {
			return true
		}
	}
	return false
}

func rootMapping(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 && doc.Content[0].Kind == yaml.MappingNode {
		return doc.Content[0]
	}
	if doc.Kind == yaml.MappingNode {
		return doc
	}
	return nil
}

func findMapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func ensureSubMap(m *yaml.Node, key string) *yaml.Node {
	if existing := findMapValue(m, key); existing != nil && existing.Kind == yaml.MappingNode {
		return existing
	}
	sub := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = sub
			return sub
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		sub,
	)
	return sub
}

func setMapScalar(m *yaml.Node, key, val, tag string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1].Kind = yaml.ScalarNode
			m.Content[i+1].Tag = tag
			m.Content[i+1].Value = val
			m.Content[i+1].Alias = nil
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: val},
	)
}

func setStringField(m *yaml.Node, key, val string, keepEmpty bool) {
	if val == "" && !keepEmpty {
		deleteMapKey(m, key)
		return
	}
	setMapScalar(m, key, val, "!!str")
}

func setStringSliceField(m *yaml.Node, key string, vals []string, keepEmpty bool) {
	if len(vals) == 0 && !keepEmpty {
		deleteMapKey(m, key)
		return
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range vals {
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			seq.HeadComment = m.Content[i+1].HeadComment
			seq.LineComment = m.Content[i+1].LineComment
			seq.FootComment = m.Content[i+1].FootComment
			m.Content[i+1] = seq
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		seq,
	)
}

func deleteMapKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func pruneMapKeys(m *yaml.Node, keep func(string) bool) {
	out := m.Content[:0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if keep(m.Content[i].Value) {
			out = append(out, m.Content[i], m.Content[i+1])
		}
	}
	m.Content = out
}
