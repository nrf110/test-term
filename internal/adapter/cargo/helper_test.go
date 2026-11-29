package cargo

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	MaybeRunHelper()
	os.Exit(m.Run())
}

func TestCargoHelperChild(t *testing.T) {
	if os.Getenv("TT_CARGO_TEST_CHILD") != "yes" {
		return
	}
	for _, key := range []string{helperModeEnv, helperSelectionEnv, helperRustdocEnv, helperOriginalRustdocEnv} {
		if _, ok := os.LookupEnv(key); ok {
			t.Fatalf("helper environment leaked: %s", key)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if os.Args[len(os.Args)-1] != "name with spaces" {
		t.Fatalf("incorrect arguments: %q", os.Args)
	}
	fmt.Printf("stdout cwd=%s rustdoc=%s\n", cwd, os.Getenv("RUSTDOC"))
	fmt.Fprintln(os.Stderr, "stderr")
	os.Exit(17)
}

func TestCargoHelperDispatch(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := canonicalExecutable(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cwd, err := canonicalExecutable(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, mode, selection, pkg string
		args                       []string
		wantRun                    bool
	}{
		{"selected executable", "runner", selected, "", []string{helperRunnerArg, self}, true},
		{"other executable", "runner", cwd, "", []string{helperRunnerArg, self}, false},
		{"selected doctest", "rustdoc", "alpha", "alpha", nil, true},
		{"other doctest", "rustdoc", "alpha", "beta", nil, false},
		{"rustdoc query", "rustdoc", "alpha", "beta", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(tc.args, "-test.run=^TestCargoHelperChild$", "--")
			if tc.mode == "rustdoc" && tc.name != "rustdoc query" {
				args = append(args, "--test")
			}
			args = append(args, "name with spaces")
			cmd := exec.Command(self, args...)
			cmd.Dir = dir
			cmd.Env = append(helperChildEnv(os.Environ()), "TT_CARGO_TEST_CHILD=yes", helperModeEnv+"="+tc.mode,
				helperSelectionEnv+"="+tc.selection, "CARGO_PKG_NAME="+tc.pkg)
			if tc.mode == "rustdoc" {
				cmd.Env = append(cmd.Env, "RUSTDOC="+self, helperRustdocEnv+"="+self, helperOriginalRustdocEnv+"=original rustdoc")
			} else {
				cmd.Env = append(cmd.Env, "RUSTDOC=original rustdoc")
			}
			out, err := cmd.CombinedOutput()
			if !tc.wantRun {
				if err != nil || len(out) != 0 {
					t.Fatalf("unselected invocation ran: %v, %s", err, out)
				}
				return
			}
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 17 || !strings.Contains(string(out), "stdout cwd=") || !strings.Contains(string(out), "rustdoc=original rustdoc") || !strings.Contains(string(out), "stderr") {
				t.Fatalf("native invocation result: %v, %s", err, out)
			}
			line, _, _ := strings.Cut(string(out), " rustdoc=")
			childDir := strings.TrimPrefix(line, "stdout cwd=")
			childDir, err = canonicalExecutable(childDir)
			if err != nil || !sameExecutable(cwd, childDir) {
				t.Fatalf("native working directory = %q, %v; want %q", childDir, err, cwd)
			}
		})
	}
}

func TestCargoHelperRejectsWorkspaceRunner(t *testing.T) {
	dir := t.TempDir()
	cargoDir := filepath.Join(dir, ".cargo")
	if err := os.Mkdir(cargoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cargoDir, "config.toml"), []byte("[target.x86_64-unknown-linux-gnu]\nrunner = ['custom', 'arg']\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rejectConfiguredRunner(dir, "x86_64-unknown-linux-gnu"); err == nil || !strings.Contains(err.Error(), "configured runner") {
		t.Fatalf("expected a configured runner refusal, got %v", err)
	}
}

func TestCargoHelperConfiguredRustdoc(t *testing.T) {
	dir, err := canonicalExecutable(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CARGO_HOME", t.TempDir())
	t.Setenv("CARGO_BUILD_RUSTDOC", "")
	cargoDir := filepath.Join(dir, ".cargo")
	if err := os.Mkdir(cargoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cargoDir, "config.toml"), []byte("[build]\nrustdoc = './custom rustdoc'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := configuredRustdoc(dir)
	if want := filepath.Join(dir, "custom rustdoc"); err != nil || got != want {
		t.Fatalf("rustdoc = %q, %v; want %q", got, err, want)
	}
	t.Setenv("CARGO_BUILD_RUSTDOC", "env rustdoc")
	got, err = configuredRustdoc(dir)
	if err != nil || got != "env rustdoc" {
		t.Fatalf("rustdoc env override = %q, %v", got, err)
	}
}
