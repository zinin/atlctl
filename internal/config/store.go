package config

import (
	"fmt"
	"slices"
)

// TokenStore abstracts credential persistence so future keyring backends can plug in (§7.6).
type TokenStore interface {
	Get(instanceURL string) (Secret, bool, error)
	Set(instanceURL string, token Secret) error
	Delete(instanceURL string) error
}

// ConfigTokenStore stores tokens directly in config.yaml's instances section.
type ConfigTokenStore struct {
	Cfg *Config
}

// Get retrieves the token for instanceURL.
func (s *ConfigTokenStore) Get(instanceURL string) (Secret, bool, error) {
	if s.Cfg == nil {
		return Secret{}, false, fmt.Errorf("nil config")
	}
	norm, err := NormalizeURL(instanceURL)
	if err != nil {
		return Secret{}, false, err
	}
	inst, ok := s.Cfg.Instances[norm]
	if !ok || inst.Token.IsEmpty() {
		return Secret{}, false, nil
	}
	return inst.Token, true, nil
}

// Set stores token under the normalized instanceURL in memory (call Cfg.Save to persist).
func (s *ConfigTokenStore) Set(instanceURL string, token Secret) error {
	if s.Cfg == nil {
		return fmt.Errorf("nil config")
	}
	norm, err := NormalizeURL(instanceURL)
	if err != nil {
		return err
	}
	inst := s.Cfg.Instances[norm]
	inst.Token = token
	s.Cfg.Instances[norm] = inst
	if !slices.Contains(s.Cfg.InstanceOrder, norm) {
		s.Cfg.InstanceOrder = append(s.Cfg.InstanceOrder, norm)
	}
	return nil
}

// Delete removes the token for instanceURL while keeping non-token instance settings.
func (s *ConfigTokenStore) Delete(instanceURL string) error {
	if s.Cfg == nil {
		return fmt.Errorf("nil config")
	}
	norm, err := NormalizeURL(instanceURL)
	if err != nil {
		return err
	}
	inst, ok := s.Cfg.Instances[norm]
	if !ok {
		return nil
	}
	inst.Token = Secret{}
	s.Cfg.Instances[norm] = inst
	return nil
}
