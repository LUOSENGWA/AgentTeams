package module

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// BundleManifest describes one installable module bundle (wheel, binary or
// directory tree). The verifier checks every listed file before the kernel
// installs or updates a module.
type BundleManifest struct {
	Module         string       `json:"module"`
	Version        string       `json:"version"`
	Channel        string       `json:"channel"`
	GitCommit      string       `json:"git_commit,omitempty"`
	PythonRequires string       `json:"python_requires,omitempty"`
	BuiltAt        string       `json:"built_at,omitempty"`
	Files          []BundleFile `json:"files"`
}

// BundleFile is one file covered by the manifest.
type BundleFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// ErrInvalidBundle marks a malformed manifest or a hash mismatch.
var ErrInvalidBundle = errors.New("module: invalid bundle")

// LoadManifest reads and validates a bundle manifest.
func LoadManifest(path string) (*BundleManifest, error) {
	m, _, err := LoadManifestBytes(path)
	return m, err
}

// LoadManifestBytes reads and validates a manifest, returning the raw bytes
// for signature verification.
func LoadManifestBytes(path string) (*BundleManifest, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("module: read manifest: %w", err)
	}
	var m BundleManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("module: parse manifest: %w", err)
	}
	if strings.TrimSpace(m.Module) == "" || strings.TrimSpace(m.Version) == "" {
		return nil, nil, fmt.Errorf("%w: module and version are required", ErrInvalidBundle)
	}
	if len(m.Files) == 0 {
		return nil, nil, fmt.Errorf("%w: no files listed", ErrInvalidBundle)
	}
	return &m, raw, nil
}

// Verify checks every listed file: the name must stay inside dir, the size
// must match, and the SHA-256 must match.
func (m *BundleManifest) Verify(dir string) error {
	for _, f := range m.Files {
		name := filepath.Clean(f.Name)
		if name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) || filepath.IsAbs(name) {
			return fmt.Errorf("%w: unsafe file name %q", ErrInvalidBundle, f.Name)
		}
		full := filepath.Join(dir, name)
		info, err := os.Stat(full)
		if err != nil {
			return fmt.Errorf("module: bundle file %q: %w", f.Name, err)
		}
		if f.Size != 0 && info.Size() != f.Size {
			return fmt.Errorf("%w: %q size %d, want %d", ErrInvalidBundle, f.Name, info.Size(), f.Size)
		}
		got, err := FileSHA256(full)
		if err != nil {
			return fmt.Errorf("module: hash %q: %w", f.Name, err)
		}
		if !strings.EqualFold(got, f.SHA256) {
			return fmt.Errorf("%w: %q sha256 %s, want %s", ErrInvalidBundle, f.Name, got, f.SHA256)
		}
	}
	return nil
}

// FileSHA256 returns the lowercase hex SHA-256 of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
