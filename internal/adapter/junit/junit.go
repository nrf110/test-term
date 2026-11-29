// Package junit integrates JUnit Platform test tasks in Gradle and Maven.
package junit

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

//go:embed gradle.gradle
var initScript []byte

const prefix = "junit:"

type Adapter struct {
	mu   sync.Mutex
	locs map[string]event.Location
}

func New() *Adapter           { return &Adapter{locs: map[string]event.Location{}} }
func (*Adapter) Name() string { return "junit" }
func (a *Adapter) Locate(id string) (event.Location, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	loc, ok := a.locs[id]
	return loc, ok
}

func exists(dir, name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }

func (*Adapter) Detect(dir string) (adapter.Detection, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return adapter.Detection{}, false
	}
	var build string
	for {
		if build == "" && exists(dir, "pom.xml") {
			root := mavenRoot(dir)
			if hasMavenPlatform(root) {
				return adapter.Detection{RootDir: root}, true
			}
		}
		if exists(dir, "settings.gradle") || exists(dir, "settings.gradle.kts") {
			build = dir
			break
		}
		if build == "" && (exists(dir, "build.gradle") || exists(dir, "build.gradle.kts")) {
			build = dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if build == "" || !hasPlatform(build) {
		return adapter.Detection{}, false
	}
	return adapter.Detection{RootDir: build}, true
}

func hasPlatform(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "build" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".gradle") && !strings.HasSuffix(path, ".gradle.kts") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, marker := range []string{"useJUnitPlatform", "useJUnitJupiter", "junit-jupiter", "kotest-runner-junit5"} {
			if strings.Contains(string(data), marker) {
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found
}

type node struct {
	Task      string   `json:"task"`
	ClassName string   `json:"className"`
	Path      []string `json:"path"`
}

func (n node) id() string { data, _ := json.Marshal(n); return prefix + string(data) }

func selection(ids []string) (map[string][]string, error) {
	tasks := map[string][]string{}
	for _, id := range ids {
		var n node
		if !strings.HasPrefix(id, prefix) || json.Unmarshal([]byte(strings.TrimPrefix(id, prefix)), &n) != nil || n.Task == "" || n.ClassName == "" {
			return nil, fmt.Errorf("invalid JUnit selection %q", id)
		}
		if !slices.Contains(tasks[n.Task], n.ClassName) {
			tasks[n.Task] = append(tasks[n.Task], n.ClassName)
		}
	}
	return tasks, nil
}

type message struct {
	node
	ProjectDir string `json:"projectDir"`
	Method     string `json:"method"`
	Suite      bool   `json:"suite"`
	Phase      string `json:"phase"`
	Status     string `json:"status"`
	Duration   int64  `json:"duration"`
	Failure    string `json:"failure"`
}

func (m message) emit(discovery bool, emit adapter.Emit) bool {
	id := m.id()
	if m.Phase == "start" {
		parent := ""
		if len(m.Path) > 1 {
			n := m.node
			n.Path = n.Path[:len(n.Path)-1]
			parent = n.id()
		}
		kind := event.KindTest
		if m.Suite {
			kind = event.KindSuite
		}
		emit(event.NodeDiscovered(id, parent, m.Path[len(m.Path)-1], kind, nil))
		if !discovery && !m.Suite {
			emit(event.NodeStarted(id))
		}
	}
	if discovery || m.Phase != "finish" {
		return false
	}
	status := event.StatusPass
	var failure *event.Failure
	switch m.Status {
	case "SKIPPED":
		status = event.StatusSkip
	case "FAILURE":
		status = event.StatusFail
		failure = &event.Failure{Message: m.Failure}
	}
	if !m.Suite || (status == event.StatusFail && m.Failure != "") {
		emit(event.NodeFinished(id, status, m.Duration, failure))
	}
	return status == event.StatusFail
}

func (a *Adapter) Discover(ctx context.Context, dir string, emit adapter.Emit) error {
	return a.execute(ctx, dir, nil, true, emit)
}
func (a *Adapter) Run(ctx context.Context, dir string, sel adapter.Selection, emit adapter.Emit) error {
	err := a.execute(ctx, dir, sel.NodeIDs, false, emit)
	if err != nil && ctx.Err() == nil {
		id := prefix + "runtime"
		emit(event.NodeDiscovered(id, "", "JUnit runtime", event.KindTest, nil))
		emit(event.NodeFinished(id, event.StatusError, 0, &event.Failure{Message: err.Error()}))
	}
	return err
}

func (a *Adapter) execute(ctx context.Context, dir string, ids []string, discovery bool, emit adapter.Emit) error {
	tasks, err := selection(ids)
	if err != nil {
		return err
	}
	sources := newSourceResolver(dir, a)
	emit = sources.emit(emit)
	if exists(dir, "pom.xml") && hasMavenPlatform(dir) {
		return executeMaven(ctx, dir, tasks, discovery, sources, emit)
	}
	data, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	temp, err := os.MkdirTemp("", "tt-junit-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	script := filepath.Join(temp, "init.gradle")
	if err := os.WriteFile(script, initScript, 0600); err != nil {
		return err
	}
	binary := "gradle"
	if exists(dir, "gradlew") {
		binary = filepath.Join(dir, "gradlew")
	}
	cmd := exec.CommandContext(ctx, binary, "--console=plain", "--no-configuration-cache", "-I", script, "ttJUnitPlatform")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TT_JUNIT_SELECTION="+string(data), fmt.Sprintf("TT_JUNIT_DISCOVERY=%t", discovery))
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var failed bool
	var diagnostic string
	for scanner.Scan() {
		line := scanner.Text()
		if payload, ok := strings.CutPrefix(line, "TT_JUNIT "); ok {
			var m message
			if err := json.Unmarshal([]byte(payload), &m); err != nil || len(m.Path) == 0 || m.Task == "" || m.ClassName == "" {
				diagnostic = "invalid JUnit event: " + line
				continue
			}
			if m.ProjectDir != "" {
				sources.scopes[m.Task] = m.ProjectDir
			}
			if m.Method != "" && m.Phase == "start" {
				sources.methods[m.id()] = m.Method
			}
			failed = m.emit(discovery, emit) || failed
		} else {
			emit(event.Output("", event.StreamStdout, line+"\n"))
			diagnostic = line
		}
	}
	if err := scanner.Err(); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	if err := cmd.Wait(); err != nil && !failed {
		return fmt.Errorf("running Gradle: %w: %s", err, diagnostic)
	}
	return ctx.Err()
}
