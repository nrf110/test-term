package cargo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	helperModeEnv            = "TT_CARGO_HELPER"
	helperSelectionEnv       = "TT_CARGO_SELECTION"
	helperRustdocEnv         = "TT_CARGO_RUSTDOC"
	helperOriginalRustdocEnv = "TT_CARGO_ORIGINAL_RUSTDOC"
	helperRunnerArg          = "__tt_cargo_runner"
)

func targetCommand(ctx context.Context, dir string, t target, args ...string) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate tt executable: %w", err)
	}
	if t.kind == "doc" {
		cmd := cargoCommand(ctx, dir, append([]string{"test", "--workspace", "--doc", "--"}, args...)...)
		rustdoc, configured := os.LookupEnv("RUSTDOC")
		if !configured {
			rustdoc, err = configuredRustdoc(dir)
			if err != nil {
				return nil, err
			}
		}
		cmd.Env = append(helperChildEnv(cmd.Env), helperModeEnv+"=rustdoc", helperSelectionEnv+"="+t.packageName,
			helperRustdocEnv+"="+commandPath(dir, rustdoc), "RUSTDOC="+self)
		if configured {
			cmd.Env = append(cmd.Env, helperOriginalRustdocEnv+"="+rustdoc)
		}
		return cmd, nil
	}
	if t.runnerTarget == "" || t.executable == "" {
		return nil, fmt.Errorf("cargo test target %s has no executable or runner target", t.id())
	}
	if err := rejectConfiguredRunner(dir, t.runnerTarget); err != nil {
		return nil, err
	}
	selected, err := canonicalExecutable(t.executable)
	if err != nil {
		return nil, fmt.Errorf("locate Cargo test executable: %w", err)
	}
	// Cargo accepts TOML string arrays for runners. Quoting preserves executable
	// paths containing spaces without introducing a shell.
	key, _ := json.Marshal(t.runnerTarget)
	runner, _ := json.Marshal([]string{self, helperRunnerArg})
	config := "target." + string(key) + ".runner=" + string(runner)
	cmd := cargoCommand(ctx, dir, append([]string{"test", "--workspace", "--tests", "--config", config, "--"}, args...)...)
	cmd.Env = append(helperChildEnv(cmd.Env), helperModeEnv+"=runner", helperSelectionEnv+"="+selected)
	return cmd, nil
}

// Cargo runners may come from the environment or config files. Avoid bypassing
// a configured runner or merging our runner into a user command on older Cargo.
func rejectConfiguredRunner(dir, triple string) error {
	env := "CARGO_TARGET_" + strings.ToUpper(strings.ReplaceAll(triple, "-", "_")) + "_RUNNER"
	if _, configured := os.LookupEnv(env); configured {
		return fmt.Errorf("cargo test isolation does not support the configured runner in %s", env)
	}
	configs, err := cargoConfigs(dir)
	if err != nil {
		return err
	}
	for _, config := range configs {
		for key, target := range config.Target {
			if target.Runner != nil && (key == triple || strings.HasPrefix(key, "cfg(")) {
				return fmt.Errorf("cargo test isolation does not support the configured runner for %s in %s", key, config.path)
			}
		}
	}
	return nil
}

func configuredRustdoc(dir string) (string, error) {
	if rustdoc := os.Getenv("CARGO_BUILD_RUSTDOC"); rustdoc != "" {
		return rustdoc, nil
	}
	configs, err := cargoConfigs(dir)
	if err != nil {
		return "", err
	}
	for _, config := range configs {
		if config.Build.Rustdoc != "" {
			return commandPath(filepath.Dir(filepath.Dir(config.path)), config.Build.Rustdoc), nil
		}
	}
	return "rustdoc", nil
}

type cargoConfig struct {
	path   string
	Target map[string]struct{ Runner any }
	Build  struct{ Rustdoc string }
}

// cargoConfigs reads only the runner and rustdoc settings, in Cargo's
// nearest-directory-first order, followed by CARGO_HOME.
func cargoConfigs(dir string) ([]cargoConfig, error) {
	var configs []cargoConfig
	read := func(dir string) error {
		for _, name := range []string{"config", "config.toml"} {
			path := filepath.Join(dir, name)
			data, err := os.ReadFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			config := cargoConfig{path: path}
			if err := toml.Unmarshal(data, &config); err != nil {
				return fmt.Errorf("read Cargo configuration %s: %w", path, err)
			}
			configs = append(configs, config)
			return nil // Cargo prefers config over config.toml if both exist.
		}
		return nil
	}
	abs, err := canonicalExecutable(dir)
	if err != nil {
		return nil, err
	}
	for {
		if err := read(filepath.Join(abs, ".cargo")); err != nil {
			return nil, err
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			break
		}
		abs = parent
	}
	cargoHome := os.Getenv("CARGO_HOME")
	if cargoHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cargoHome = filepath.Join(home, ".cargo")
	} else if !filepath.IsAbs(cargoHome) {
		cargoHome = filepath.Join(dir, cargoHome)
	}
	if err := read(cargoHome); err != nil {
		return nil, err
	}
	return configs, nil
}

func commandPath(dir, path string) string {
	if !filepath.IsAbs(path) && (strings.ContainsRune(path, filepath.Separator) || strings.ContainsRune(path, '/')) {
		// RUSTDOC paths containing a separator are resolved relative to where
		// Cargo was launched, not the package's execution directory.
		if abs, err := filepath.Abs(filepath.Join(dir, path)); err == nil {
			return abs
		}
	}
	return path
}

func canonicalExecutable(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func sameExecutable(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func helperChildEnv(env []string) []string {
	return slices.DeleteFunc(env, func(value string) bool {
		key := environmentKey(value)
		return key == helperModeEnv || key == helperSelectionEnv || key == helperRustdocEnv || key == helperOriginalRustdocEnv
	})
}

func environmentKey(entry string) string {
	key, _, _ := strings.Cut(entry, "=")
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}

// MaybeRunHelper dispatches an explicit Cargo test runner or rustdoc invocation
// before normal tt command processing. The helper exits with the native status.
func MaybeRunHelper() {
	args := os.Args[1:]
	switch os.Getenv(helperModeEnv) {
	case "runner":
		if len(args) > 0 && args[0] == helperRunnerArg {
			os.Exit(runCargoRunner(args[1:]))
		}
	case "rustdoc":
		self, err := os.Executable()
		if err == nil && sameExecutable(self, os.Getenv("RUSTDOC")) {
			os.Exit(runCargoRustdoc(args))
		}
	}
}

func runCargoRunner(args []string) int {
	selected := os.Getenv(helperSelectionEnv)
	if selected == "" || len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Cargo runner helper: missing test executable")
		return 1
	}
	executable, err := canonicalExecutable(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !sameExecutable(executable, selected) {
		return 0
	}
	return runHelperCommand(executable, args[1:], helperChildEnv(os.Environ()))
}

func runCargoRustdoc(args []string) int {
	if slices.Contains(args, "--test") {
		selected := os.Getenv(helperSelectionEnv)
		pkg := os.Getenv("CARGO_PKG_NAME")
		if selected == "" || pkg == "" {
			fmt.Fprintln(os.Stderr, "Cargo rustdoc helper: missing package name")
			return 1
		}
		if pkg != selected {
			return 0
		}
	}
	rustdoc := os.Getenv(helperRustdocEnv)
	if rustdoc == "" {
		fmt.Fprintln(os.Stderr, "Cargo rustdoc helper: missing rustdoc executable")
		return 1
	}
	env := helperChildEnv(os.Environ())
	env = slices.DeleteFunc(env, func(value string) bool { return environmentKey(value) == "RUSTDOC" })
	if original, ok := os.LookupEnv(helperOriginalRustdocEnv); ok {
		env = append(env, "RUSTDOC="+original)
	}
	return runHelperCommand(rustdoc, args, env)
}

func runHelperCommand(program string, args, env []string) int {
	cmd := exec.Command(program, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
