package junit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

func TestMavenReportsIgnoreStaleAndWaitForCompleteXML(t *testing.T) {
	dir := t.TempDir()
	target := mavenTarget{Task: "maven:demo:app:test:default-test", ReportsDir: dir}
	stale := `<testsuite name="demo.StaleTest"><testcase classname="demo.StaleTest" name="old"/></testsuite>`
	writeMavenFixture(t, dir, "TEST-demo.StaleTest.xml", stale)
	reports, err := snapshotMavenReports([]mavenTarget{target})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "TEST-demo.ExampleTest.xml")
	if err := os.WriteFile(path, []byte(`<testsuite name="demo.ExampleTest">`), 0600); err != nil {
		t.Fatal(err)
	}
	var events []event.Event
	emit := func(e event.Event) { events = append(events, e) }
	if err := reports.collect(emit); err == nil || len(events) != 0 {
		t.Fatalf("partial report produced results: %v %+v", err, events)
	}
	complete := `<testsuite name="demo.ExampleTest" failures="1" errors="1">
<testcase classname="demo.ExampleTest" name="pass" time="0.125"/>
<testcase classname="demo.ExampleTest" name="fail"><failure message="expected">assertion stack</failure></testcase>
<testcase classname="demo.ExampleTest" name="error"><error message="boom">exception stack</error></testcase>
<testcase classname="demo.ExampleTest" name="skip"><skipped/></testcase>
</testsuite>`
	if err := os.WriteFile(path, []byte(complete), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reports.collect(emit); err != nil {
		t.Fatal(err)
	}
	root := mavenClassNode(target.Task, "demo.ExampleTest").id()
	want := map[string]event.Status{"pass": event.StatusPass, "fail": event.StatusFail, "error": event.StatusError, "skip": event.StatusSkip}
	names := map[string]string{}
	for _, e := range events {
		if e.Name == "demo.StaleTest" {
			t.Fatal("stale report emitted")
		}
		if e.Type == event.TypeNodeDiscovered && e.ParentID == root {
			names[e.NodeID] = e.Name
		}
		if e.Type != event.TypeNodeFinished {
			continue
		}
		name := names[e.NodeID]
		if want[name] != e.Status {
			t.Fatalf("unexpected outcome for %s: %s", name, e.Status)
		}
		if name == "pass" && e.DurationMs != 125 {
			t.Fatalf("duration=%d", e.DurationMs)
		}
		if name == "fail" && (e.Failure == nil || e.Failure.Message != "assertion stack") {
			t.Fatalf("failure details: %+v", e.Failure)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Fatalf("missing outcomes: %v", want)
	}
	events = nil
	if err := reports.collect(emit); err != nil || len(events) != 0 {
		t.Fatalf("unchanged report emitted twice: %v %+v", err, events)
	}
}
