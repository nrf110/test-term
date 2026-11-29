package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootVersion(t *testing.T) {
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute --version: %v", err)
	}

	got := out.String()
	if !strings.HasPrefix(got, "tt ") {
		t.Fatalf("version output = %q, want prefix %q", got, "tt ")
	}
	if strings.Contains(got, "{{") {
		t.Fatalf("version template not rendered: %q", got)
	}
}

func TestRootHelpFlag(t *testing.T) {
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute --help: %v", err)
	}

	if !strings.Contains(out.String(), "terminal-UI test runner") {
		t.Fatalf("expected help text, got %q", out.String())
	}
}

func TestRegistryDetectsMultipleFrameworks(t *testing.T) {
	// JS test runners may coexist alongside Go, Python, and Rust.
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.23\n")
	write("package.json", `{"scripts":{"test:bun":"bun test"},"devDependencies":{"vitest":"^2.0.0","jest":"^30.0.0","@playwright/test":"^1.56.0"}}`)
	write("test_thing.py", "def test_ok():\n    assert True\n")
	write("Cargo.toml", "[package]\nname = \"mixed\"\nversion = \"0.1.0\"\n")

	detected := registry().Detect(dir)
	got := map[string]bool{}
	for _, d := range detected {
		got[d.Adapter.Name()] = true
	}
	for _, name := range []string{"go", "vitest", "jest", "playwright", "pytest", "bun", "cargo"} {
		if !got[name] {
			t.Errorf("framework %q not detected in mixed project", name)
		}
	}
}

func TestIsExposed(t *testing.T) {
	loopback := []string{"127.0.0.1:7878", "localhost:7878", "[::1]:7878", "127.0.0.1", "::1"}
	exposed := []string{":7878", "0.0.0.0:7878", "[::]:7878", "0.0.0.0", "::", "", "192.168.1.5:7878", "example.com:7878"}

	for _, a := range loopback {
		if isExposed(a) {
			t.Errorf("isExposed(%q) = true, want false (loopback)", a)
		}
	}
	for _, a := range exposed {
		if !isExposed(a) {
			t.Errorf("isExposed(%q) = false, want true (must require token)", a)
		}
	}
}

func TestRootNoFrameworksDetected(t *testing.T) {
	// In an empty directory the root command reports no frameworks and exits 0,
	// without attempting to launch the TUI.
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{t.TempDir()})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute on empty dir: %v", err)
	}
	if !strings.Contains(out.String(), "No supported test frameworks") {
		t.Fatalf("expected no-frameworks message, got %q", out.String())
	}
}
