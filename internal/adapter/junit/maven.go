package junit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

type mavenOutput chan string

func (o mavenOutput) Write(data []byte) (int, error) {
	o <- string(data)
	return len(data), nil
}

func runMaven(ctx context.Context, dir string, args []string, emit adapter.Emit, collect func() error) error {
	binary := "mvn"
	if exists(dir, "mvnw") {
		binary = filepath.Join(dir, "mvnw")
	}
	cmd := exec.CommandContext(ctx, binary, append([]string{"-B", "-ntp", "-Dstyle.color=never"}, args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	configureMavenCancellation(cmd)
	output := make(mavenOutput, 16)
	cmd.Stdout = output
	cmd.Stderr = output
	done := make(chan error, 1)
	go func() { done <- cmd.Run(); close(output) }()
	var ticks <-chan time.Time
	if collect != nil {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		ticks = ticker.C
	}
	var diagnostic string
	for {
		select {
		case text, ok := <-output:
			if !ok {
				err := <-done
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if collect != nil {
					if collectErr := collect(); collectErr != nil {
						return collectErr
					}
				}
				if err != nil {
					return fmt.Errorf("running Maven: %w: %s", err, strings.TrimSpace(diagnostic))
				}
				return nil
			}
			emit(event.Output("", event.StreamStdout, text))
			if strings.Contains(text, "[ERROR]") {
				diagnostic = text
			}
		case <-ticks:
			// Reports may still be being written. The final scan checks for errors.
			_ = collect()
		}
	}
}

func mavenTargets(ctx context.Context, dir string, discovery bool, emit adapter.Emit) ([]mavenTarget, error) {
	temp, err := os.MkdirTemp("", "tt-maven-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	pom := filepath.Join(temp, "effective.xml")
	args := []string{"org.apache.maven.plugins:maven-help-plugin:3.4.0:effective-pom", "-Doutput=" + pom}
	if discovery {
		args = append(args, "test-compile")
	}
	if err := runMaven(ctx, dir, args, emit, nil); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(pom)
	if err != nil {
		return nil, err
	}
	return effectiveMavenTargets(dir, data)
}

func mavenHasClass(target mavenTarget, class string) bool {
	return exists(target.ClassesDir, strings.ReplaceAll(class, ".", string(filepath.Separator))+".class")
}

func mavenRunArgs(targets []mavenTarget, selected map[string][]string) ([]string, error) {
	phases := map[string][]string{}
	projects := map[string]bool{}
	for _, target := range targets {
		classes, ok := selected[target.Task]
		if len(selected) > 0 && !ok {
			continue
		}
		if _, ok := phases[target.Phase]; !ok {
			phases[target.Phase] = nil
		}
		for _, class := range classes {
			if !slices.Contains(phases[target.Phase], class) {
				phases[target.Phase] = append(phases[target.Phase], class)
			}
		}
		projects[target.Project] = true
	}
	for task := range selected {
		if !slices.ContainsFunc(targets, func(t mavenTarget) bool { return t.Task == task }) {
			return nil, fmt.Errorf("selected Maven test execution %s no longer exists", task)
		}
	}
	if len(phases) == 0 {
		return nil, fmt.Errorf("no enabled Maven test executions")
	}
	phase := mavenUnit
	if _, ok := phases[mavenIntegration]; ok {
		phase = "verify"
	}
	args := []string{phase, "-Dmaven.test.failure.ignore=true"}
	if len(selected) == 0 {
		return args, nil
	}
	for _, target := range targets {
		for _, class := range phases[target.Phase] {
			if !slices.Contains(selected[target.Task], class) && mavenHasClass(target, class) {
				return nil, fmt.Errorf("cannot select %s independently of %s: Maven class filters apply to all selected reactor projects and executions", class, target.Task)
			}
		}
	}
	projectList := make([]string, 0, len(projects))
	for project := range projects {
		projectList = append(projectList, project)
	}
	sort.Strings(projectList)
	args = append(args, "-pl", strings.Join(projectList, ","), "-am")
	args = append(args, "-Dtest="+mavenFilter(phases[mavenUnit]), "-Dsurefire.failIfNoSpecifiedTests=false")
	if phase == "verify" {
		args = append(args, "-Dit.test="+mavenFilter(phases[mavenIntegration]), "-Dfailsafe.failIfNoSpecifiedTests=false")
	}
	return args, nil
}

func mavenFilter(classes []string) string {
	if len(classes) == 0 {
		return "!**/*"
	}
	sort.Strings(classes)
	return strings.Join(classes, ",")
}

func executeMaven(ctx context.Context, dir string, selected map[string][]string, discovery bool, sources *sourceResolver, emit adapter.Emit) error {
	targets, err := mavenTargets(ctx, dir, discovery, emit)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no enabled Maven Surefire or Failsafe test executions")
	}
	for _, target := range targets {
		sources.scopes[target.Task] = target.BaseDir
	}
	if discovery {
		for _, target := range targets {
			if err := discoverMavenClasses(target, emit); err != nil {
				return err
			}
		}
		return nil
	}
	args, err := mavenRunArgs(targets, selected)
	if err != nil {
		return err
	}
	reports, err := snapshotMavenReports(targets)
	if err != nil {
		return err
	}
	if err := runMaven(ctx, dir, args, emit, func() error { return reports.collect(emit) }); err != nil {
		return err
	}
	for task, classes := range selected {
		for _, class := range classes {
			if !reports.Reported[mavenClassNode(task, class).id()] {
				return fmt.Errorf("missing Maven report for selected class %s in %s", class, task)
			}
		}
	}
	return nil
}
