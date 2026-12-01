package config

import "encoding/json"

// Secret holds a sensitive token value while preventing accidental serialization or printing.
type Secret struct {
	value string
}

// NewSecret wraps raw in a Secret.
func NewSecret(raw string) Secret {
	return Secret{value: raw}
}

// Value returns the underlying secret string. Callers must only pass this to
// HTTP Authorization headers or config file persistence.
func (s Secret) Value() string {
	return s.value
}

// IsEmpty reports whether no secret value is set.
func (s Secret) IsEmpty() bool {
	return s.value == ""
}

// String masks the secret for fmt printing.
func (s Secret) String() string {
	if s.value == "" {
		return ""
	}
	return "<redacted>"
}

// GoString masks the secret for %#v formatting.
func (s Secret) GoString() string {
	if s.value == "" {
		return `config.Secret("")`
	}
	return `config.Secret("<redacted>")`
}

// MarshalText masks the secret when encoding as text.
func (s Secret) MarshalText() ([]byte, error) {
	if s.value == "" {
		return nil, nil
	}
	return []byte("<redacted>"), nil
}

// MarshalJSON masks the secret when encoding as JSON.
func (s Secret) MarshalJSON() ([]byte, error) {
	if s.value == "" {
		return json.Marshal("")
	}
	return json.Marshal("<redacted>")
}
