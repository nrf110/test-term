package junit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func requireSource(t *testing.T, loc *event.Location, file string, line int) {
	t.Helper()
	if loc == nil {
		t.Fatalf("missing source for %s:%d", file, line)
	}
	actual, _ := filepath.EvalSymlinks(loc.File)
	expected, _ := filepath.EvalSymlinks(file)
	if actual != expected || loc.Line != line {
		t.Fatalf("location %+v; want %s:%d", loc, file, line)
	}
}

func TestSourceNavigation(t *testing.T) {
	dir := t.TempDir()
	writeMavenFixture(t, dir, "build.gradle", "test { useJUnitPlatform() }")
	writeMavenFixture(t, dir, "app/src/test/java/demo/Example.java", `package demo;
class Example {
 // void works() {}
 @Test void works() {
   throw new AssertionError();
 }
}`)
	writeMavenFixture(t, dir, "other/src/test/java/demo/Example.java", `package demo;
class Example { void works() {} }`)
	writeMavenFixture(t, dir, "app/src/test/kotlin/demo/Specs.kt", `package demo
class ExampleSpec : FunSpec({
 // test("works fine") {}
 test("works fine") { error("oops") }
})`)
	script := `#!/bin/sh
printf '%s\n' '{"task":":app:test","className":"demo.Example","path":["Example","custom title"],"method":"works()","phase":"start"}' '{"task":":app:test","className":"demo.Example","path":["Example","custom title"],"phase":"finish","status":"FAILURE","failure":"java.lang.AssertionError\n\tat org.junit.Assert.fail(Assert.java:1)\n\tat demo.Example.works(Example.java:5)"}' '{"task":":app:test","className":"demo.ExampleSpec","path":["ExampleSpec","works fine"],"phase":"start"}' | while IFS= read -r line; do printf 'TT_JUNIT %s\n' "$line"; done
`
	if err := os.WriteFile(filepath.Join(dir, "gradlew"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a := New()
	var events []event.Event
	if err := a.Run(context.Background(), dir, adapter.Selection{}, func(e event.Event) { events = append(events, e) }); err != nil {
		t.Fatal(err)
	}
	var java, kotlin, failed bool
	for _, e := range events {
		switch e.Name {
		case "custom title":
			requireSource(t, e.Location, filepath.Join(dir, "app/src/test/java/demo/Example.java"), 4)
			java = true
		case "works fine":
			requireSource(t, e.Location, filepath.Join(dir, "app/src/test/kotlin/demo/Specs.kt"), 4)
			kotlin = true
		}
		if e.Status == event.StatusFail {
			if e.Failure == nil || len(e.Failure.Frames) != 1 {
				t.Fatalf("failure frames: %+v", e.Failure)
			}
			frame := e.Failure.Frames[0]
			requireSource(t, &event.Location{File: frame.File, Line: frame.Line}, filepath.Join(dir, "app/src/test/java/demo/Example.java"), 5)
			failed = true
		}
	}
	if !java || !kotlin || !failed {
		t.Fatalf("missing events java=%v kotlin=%v failure=%v", java, kotlin, failed)
	}
}
