package junit

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

type mavenReport struct {
	XMLName  xml.Name    `xml:"testsuite"`
	Name     string      `xml:"name,attr"`
	Failures int         `xml:"failures,attr"`
	Errors   int         `xml:"errors,attr"`
	Cases    []mavenCase `xml:"testcase"`
}

type mavenCase struct {
	Name      string        `xml:"name,attr"`
	ClassName string        `xml:"classname,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *mavenFailure `xml:"failure"`
	Error     *mavenFailure `xml:"error"`
	Skipped   *struct{}     `xml:"skipped"`
}

type mavenFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

func (f *mavenFailure) detail() *event.Failure {
	text := strings.TrimSpace(f.Text)
	if text == "" {
		text = strings.TrimSpace(f.Type + ": " + f.Message)
	}
	return &event.Failure{Message: text}
}

func (c mavenCase) outcome() (event.Status, *event.Failure) {
	switch {
	case c.Error != nil:
		return event.StatusError, c.Error.detail()
	case c.Failure != nil:
		return event.StatusFail, c.Failure.detail()
	case c.Skipped != nil:
		return event.StatusSkip, nil
	default:
		return event.StatusPass, nil
	}
}

func (c mavenCase) duration() int64 {
	seconds, _ := strconv.ParseFloat(c.Time, 64)
	return int64(seconds * 1000)
}

func (r mavenReport) emit(target mavenTarget, reported map[string]bool, emit adapter.Emit) error {
	if len(r.Cases) == 0 && r.Failures+r.Errors > 0 {
		return fmt.Errorf("failures without test cases in Maven report %q", r.Name)
	}
	counts := map[string]int{}
	for _, c := range r.Cases {
		className := c.ClassName
		if className == "" {
			className = r.Name
		}
		className = strings.TrimSuffix(className, " ("+target.ReportNameSuffix+")")
		class, nested, _ := strings.Cut(className, "$")
		if class == "" {
			return fmt.Errorf("test without a class in Maven report %q", r.Name)
		}
		root := mavenClassNode(target.Task, class)
		rootID := root.id()
		emit(event.NodeDiscovered(rootID, "", class, event.KindSuite, nil))
		reported[rootID] = true
		parent := root
		if nested != "" {
			parent.Path = append(parent.Path, nested)
			emit(event.NodeDiscovered(parent.id(), rootID, nested, event.KindSuite, nil))
		}
		leaf := parent
		leaf.Path = append(leaf.Path, c.Name)
		key := leaf.id()
		counts[key]++
		if counts[key] > 1 {
			leaf.Path = append(leaf.Path, fmt.Sprintf("#%d", counts[key]))
		}
		emit(event.NodeDiscovered(leaf.id(), parent.id(), c.Name, event.KindTest, nil))
		status, failure := c.outcome()
		emit(event.NodeFinished(leaf.id(), status, c.duration(), failure))
	}
	return nil
}

type reportStamp struct {
	Modified time.Time
	Size     int64
}

type reportFile struct {
	Path   string
	Stamp  reportStamp
	Target mavenTarget
}

func mavenReportFiles(target mavenTarget) ([]reportFile, error) {
	entries, err := os.ReadDir(target.ReportsDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []reportFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "TEST-") || !strings.HasSuffix(entry.Name(), ".xml") {
			continue
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, reportFile{Path: filepath.Join(target.ReportsDir, entry.Name()), Stamp: reportStamp{info.ModTime(), info.Size()}, Target: target})
	}
	return files, nil
}

type mavenReports struct {
	Targets  []mavenTarget
	Seen     map[string]reportStamp
	Reported map[string]bool
}

func snapshotMavenReports(targets []mavenTarget) (*mavenReports, error) {
	r := &mavenReports{Targets: targets, Seen: map[string]reportStamp{}, Reported: map[string]bool{}}
	dirs := map[string]string{}
	for _, target := range targets {
		if other := dirs[target.ReportsDir]; other != "" {
			return nil, fmt.Errorf("shared Maven report directory %s for test executions %s and %s", target.ReportsDir, other, target.Task)
		}
		dirs[target.ReportsDir] = target.Task
		files, err := mavenReportFiles(target)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			r.Seen[file.Path] = file.Stamp
		}
	}
	return r, nil
}

func (r *mavenReports) collect(emit adapter.Emit) error {
	var firstErr error
	for _, target := range r.Targets {
		files, err := mavenReportFiles(target)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, file := range files {
			if stamp, ok := r.Seen[file.Path]; ok && stamp == file.Stamp {
				continue
			}
			if err := r.read(file, emit); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (r *mavenReports) read(file reportFile, emit adapter.Emit) error {
	data, err := os.ReadFile(file.Path)
	if err != nil {
		return err
	}
	var report mavenReport
	if err := xml.Unmarshal(data, &report); err != nil {
		return fmt.Errorf("reading %s: %w", file.Path, err)
	}
	if err := report.emit(file.Target, r.Reported, emit); err != nil {
		return err
	}
	r.Seen[file.Path] = file.Stamp
	return nil
}
