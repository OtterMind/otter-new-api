package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const maxCredentialSecretFileBytes = 8192

var (
	ErrSecretRefInvalid            = errors.New("invalid secret reference")
	ErrSecretRefUnpinned           = errors.New("secret reference must pin an immutable version")
	ErrSecretMountDisabled         = errors.New("credential pool secret directory is not configured")
	ErrSecretEnvRefDisabled        = errors.New("credential pool env secret references are disabled")
	ErrSecretEnvDisallowed         = errors.New("env secret reference violates allowed prefix or naming policy")
	ErrSecretPathEscapes           = errors.New("file secret reference escapes trusted secret mount")
	ErrSecretFilePermission        = errors.New("secret file permissions are too permissive")
	ErrSecretEmpty                 = errors.New("resolved secret material is empty")
	ErrSecretFingerprintKeyMissing = errors.New("credential pool fingerprint key is not configured")
	ErrSecretFingerprintMissing    = errors.New("credential secret fingerprint is missing")
	ErrSecretFingerprintMismatch   = errors.New("credential secret fingerprint verification failed")
)

var (
	envSecretNamePattern   = regexp.MustCompile(`^[A-Z0-9_]+$`)
	envVersionPinPattern   = regexp.MustCompile(`_V[0-9]+$`)
	fileVersionPinPattern  = regexp.MustCompile(`(?i)(^|[/._@-])v[0-9]+($|[/._-])`)
	floatingVersionSegment = regexp.MustCompile(`(?i)(^|[/._@-])(latest|current)($|[/._-])`)
)

// SecretResolver resolves pinned versioned secret references from operator-trusted
// local mounts or strictly prefixed environment variables. Network URLs and
// plaintext values are always rejected (fail closed).
type SecretResolver struct {
	SecretDir        string
	AllowEnvRefs     bool
	AllowedEnvPrefix string
}

func DefaultSecretResolver() SecretResolver {
	return SecretResolver{
		SecretDir:        common.CredentialPoolSecretDir,
		AllowEnvRefs:     common.CredentialPoolAllowEnvRefs,
		AllowedEnvPrefix: common.CredentialPoolAllowedEnvPrefix,
	}
}

// ValidateSecretRefSyntax verifies that ref uses an allowed scheme (`file:` or
// `env:`) and pins an explicit immutable version without floating aliases.
func (r SecretResolver) ValidateSecretRefSyntax(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("%w: empty reference", ErrSecretRefInvalid)
	}
	if strings.ContainsAny(ref, "\r\n\x00") {
		return fmt.Errorf("%w: control characters not allowed", ErrSecretRefInvalid)
	}
	scheme, target, ok := strings.Cut(ref, ":")
	if !ok {
		return fmt.Errorf("%w: missing scheme (only pinned file: or env: refs are allowed)", ErrSecretRefInvalid)
	}
	switch scheme {
	case "file":
		return r.validateFileTargetSyntax(target)
	case "env":
		return r.validateEnvTargetSyntax(target)
	default:
		return fmt.Errorf("%w: unsupported scheme %q", ErrSecretRefInvalid, scheme)
	}
}

func (r SecretResolver) validateFileTargetSyntax(target string) error {
	if target == "" {
		return fmt.Errorf("%w: empty file path", ErrSecretRefInvalid)
	}
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\") || filepath.IsAbs(target) {
		return fmt.Errorf("%w: file secret ref must be relative to trusted mount", ErrSecretPathEscapes)
	}
	if strings.Contains(target, "\\") || strings.Contains(target, ":") {
		return fmt.Errorf("%w: invalid path separators", ErrSecretRefInvalid)
	}
	for segment := range strings.SplitSeq(target, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("%w: invalid path segment %q", ErrSecretPathEscapes, segment)
		}
		if strings.EqualFold(segment, "latest") || strings.EqualFold(segment, "current") {
			return fmt.Errorf("%w: floating alias %q is forbidden", ErrSecretRefUnpinned, segment)
		}
	}
	if floatingVersionSegment.MatchString(target) {
		return fmt.Errorf("%w: floating version alias in %q", ErrSecretRefUnpinned, target)
	}
	if !fileVersionPinPattern.MatchString(target) {
		return fmt.Errorf("%w: file ref %q must include a pinned version segment such as v1", ErrSecretRefUnpinned, target)
	}
	return nil
}

func (r SecretResolver) validateEnvTargetSyntax(name string) error {
	if !r.AllowEnvRefs {
		return ErrSecretEnvRefDisabled
	}
	prefix := strings.TrimSpace(r.AllowedEnvPrefix)
	if prefix == "" {
		return fmt.Errorf("%w: allowed env prefix is empty", ErrSecretEnvDisallowed)
	}
	if !envSecretNamePattern.MatchString(name) {
		return fmt.Errorf("%w: invalid env variable name", ErrSecretEnvDisallowed)
	}
	if !strings.HasPrefix(name, prefix) || len(name) <= len(prefix) {
		return fmt.Errorf("%w: env variable must start with %s", ErrSecretEnvDisallowed, prefix)
	}
	if strings.HasSuffix(name, "_LATEST") || strings.HasSuffix(name, "_CURRENT") ||
		strings.Contains(name, "_LATEST_") || strings.Contains(name, "_CURRENT_") {
		return fmt.Errorf("%w: floating env alias is forbidden", ErrSecretRefUnpinned)
	}
	if !envVersionPinPattern.MatchString(name) {
		return fmt.Errorf("%w: env secret ref must end with pinned version suffix _V<num>", ErrSecretRefUnpinned)
	}
	return nil
}

// Resolve materializes the secret value for a validated pinned secret reference.
// Callers must never log, persist, or return the returned secret.
func (r SecretResolver) Resolve(ref string) (string, error) {
	if err := r.ValidateSecretRefSyntax(ref); err != nil {
		return "", err
	}
	scheme, target, _ := strings.Cut(strings.TrimSpace(ref), ":")
	switch scheme {
	case "file":
		return r.resolveFileSecret(target)
	case "env":
		return r.resolveEnvSecret(target)
	default:
		return "", fmt.Errorf("%w: unsupported scheme %q", ErrSecretRefInvalid, scheme)
	}
}

func (r SecretResolver) resolveFileSecret(relPath string) (string, error) {
	rootDir := strings.TrimSpace(r.SecretDir)
	if rootDir == "" {
		return "", ErrSecretMountDisabled
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", fmt.Errorf("%w: trusted secret directory unavailable", ErrSecretMountDisabled)
	}
	defer root.Close()

	file, err := root.Open(filepath.FromSlash(relPath))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "escape") || errors.Is(err, os.ErrInvalid) {
			return "", ErrSecretPathEscapes
		}
		if errors.Is(err, os.ErrPermission) {
			return "", ErrSecretFilePermission
		}
		return "", fmt.Errorf("%w: secret file unavailable", ErrSecretRefInvalid)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("%w: secret file unavailable", ErrSecretRefInvalid)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: secret path must be a regular file", ErrSecretRefInvalid)
	}
	if info.Mode().Perm()&0o007 != 0 || info.Mode().Perm()&0o022 != 0 {
		return "", ErrSecretFilePermission
	}
	if info.Size() > maxCredentialSecretFileBytes {
		return "", fmt.Errorf("%w: secret file exceeds %d bytes", ErrSecretRefInvalid, maxCredentialSecretFileBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxCredentialSecretFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: secret file unreadable", ErrSecretRefInvalid)
	}
	if len(raw) > maxCredentialSecretFileBytes {
		return "", fmt.Errorf("%w: secret file exceeds %d bytes", ErrSecretRefInvalid, maxCredentialSecretFileBytes)
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return "", ErrSecretEmpty
	}
	if strings.ContainsAny(secret, "\r\n\x00") {
		return "", fmt.Errorf("%w: static secret must be single-line without control characters", ErrSecretRefInvalid)
	}
	return secret, nil
}

func (r SecretResolver) resolveEnvSecret(name string) (string, error) {
	secret, ok := os.LookupEnv(name)
	if !ok {
		return "", fmt.Errorf("%w: env secret is not set", ErrSecretRefInvalid)
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", ErrSecretEmpty
	}
	if strings.ContainsAny(secret, "\r\n\x00") {
		return "", fmt.Errorf("%w: static secret must be single-line without control characters", ErrSecretRefInvalid)
	}
	return secret, nil
}

func secretFingerprintKey() (string, error) {
	key := strings.TrimSpace(os.Getenv(common.CredentialPoolFingerprintKeyEnv))
	if key == "" {
		return "", ErrSecretFingerprintKeyMissing
	}
	return key, nil
}

// ComputeSecretFingerprint returns a keyed HMAC-SHA256 hex digest for
// controlled in-process deduplication and integrity verification without
// persisting or exporting plaintext. It requires a stable operator-configured
// key and returns empty when the key is unset.
func ComputeSecretFingerprint(secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return ""
	}
	key, err := secretFingerprintKey()
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(secret))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifySecretFingerprint(secret, expectedFingerprint string) error {
	key, err := secretFingerprintKey()
	if err != nil {
		return err
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return ErrSecretEmpty
	}
	expectedFingerprint = strings.TrimSpace(expectedFingerprint)
	if expectedFingerprint == "" {
		return ErrSecretFingerprintMissing
	}
	expectedMAC, err := hex.DecodeString(expectedFingerprint)
	if err != nil || len(expectedMAC) != sha256.Size {
		return ErrSecretFingerprintMismatch
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(secret))
	if !hmac.Equal(mac.Sum(nil), expectedMAC) {
		return ErrSecretFingerprintMismatch
	}
	return nil
}

// ScrubSecretFromText redacts any resolved secret (raw or URL-encoded) from
// diagnostic messages before logging or returning them.
func ScrubSecretFromText(text string, secrets ...string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	out := text
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		if secret == "" {
			continue
		}
		out = strings.ReplaceAll(out, secret, "[REDACTED]")
		if escaped := url.QueryEscape(secret); escaped != "" && escaped != secret {
			out = strings.ReplaceAll(out, escaped, "[REDACTED]")
		}
	}
	return out
}

// CanonicalOrigin normalizes a URL to scheme://host[:port] with default ports
// (80 for http, 443 for https) stripped, rejecting userinfo and fragments.
func CanonicalOrigin(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("empty upstream URL")
	}
	if strings.ContainsAny(rawURL, "\r\n\x00") {
		return "", errors.New("invalid upstream URL")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed == nil {
		return "", fmt.Errorf("invalid upstream URL: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported upstream URL scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" || parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("upstream URL must specify host without userinfo or fragment")
	}
	host := canonicalOriginHost(scheme, parsed.Host)
	if host == "" {
		return "", errors.New("invalid upstream host")
	}
	return scheme + "://" + host, nil
}

func canonicalOriginHost(scheme, host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || strings.ContainsAny(host, " \t") {
		return ""
	}
	if hostname, port, err := net.SplitHostPort(host); err == nil {
		hostname = strings.TrimSuffix(strings.TrimSpace(hostname), ".")
		if hostname == "" || port == "" {
			return ""
		}
		for i := range len(port) {
			if port[i] < '0' || port[i] > '9' {
				return ""
			}
		}
		portNum, portErr := strconv.Atoi(port)
		if portErr != nil || portNum < 1 || portNum > 65535 {
			return ""
		}
		if (scheme == "http" && portNum == 80) || (scheme == "https" && portNum == 443) {
			if strings.Contains(hostname, ":") {
				return "[" + hostname + "]"
			}
			return hostname
		}
		return net.JoinHostPort(hostname, strconv.Itoa(portNum))
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		inner := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
		if net.ParseIP(inner) == nil {
			return ""
		}
		return "[" + inner + "]"
	}
	if strings.Contains(host, ":") {
		return ""
	}
	return strings.TrimSuffix(host, ".")
}

// OriginMatchesAllowed verifies that targetURL has a canonical origin present
// in allowedOrigins. Empty or malformed allowlists fail closed.
func OriginMatchesAllowed(targetURL string, allowedOrigins []string) (string, bool) {
	origin, err := CanonicalOrigin(targetURL)
	if err != nil || len(allowedOrigins) == 0 {
		return "", false
	}
	matched := false
	for _, allowed := range allowedOrigins {
		canonicalAllowed, err := CanonicalOrigin(allowed)
		if err != nil {
			return "", false
		}
		if origin == canonicalAllowed {
			matched = true
		}
	}
	return origin, matched
}
