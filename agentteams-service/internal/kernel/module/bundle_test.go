package module

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeBundle(t *testing.T, dir, name, body string, tamper bool) *BundleManifest {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "dist", name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := FileSHA256(p)
	if err != nil {
		t.Fatal(err)
	}
	if tamper {
		sum = "deadbeef"
	}
	return &BundleManifest{
		Module: "powercontext", Version: "1.0.0", Channel: "alpha",
		Files: []BundleFile{{Name: filepath.Join("dist", name), SHA256: sum, Size: int64(len(body))}},
	}
}

func TestBundleVerify(t *testing.T) {
	dir := t.TempDir()
	m := writeBundle(t, dir, "pc.whl", "wheel-bytes", false)
	if err := m.Verify(dir); err != nil {
		t.Fatalf("verify: %v", err)
	}
	tampered := writeBundle(t, dir, "pc.whl", "wheel-bytes", true)
	if err := tampered.Verify(dir); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("tampered error = %v", err)
	}
}

func TestBundleRejectsUnsafeAndMissing(t *testing.T) {
	dir := t.TempDir()
	m := writeBundle(t, dir, "pc.whl", "x", false)
	m.Files[0].Name = "../escape.whl"
	if err := m.Verify(dir); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("escape error = %v", err)
	}
	m2 := writeBundle(t, dir, "pc.whl", "x", false)
	m2.Files[0].Name = "dist/missing.whl"
	if err := m2.Verify(dir); err == nil {
		t.Fatalf("missing file should fail")
	}
}

func TestLoadManifest(t *testing.T) {
	dir := t.TempDir()
	m := writeBundle(t, dir, "pc.whl", "x", false)
	raw, _ := json.Marshal(m)
	path := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadManifest(path)
	if err != nil || got.Module != "powercontext" {
		t.Fatalf("load = %+v %v", got, err)
	}
	var bad BundleManifest
	bad.Module = "pc"
	raw, _ = json.Marshal(bad)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("invalid manifest error = %v", err)
	}
}
