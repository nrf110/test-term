package junit

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealPlatform(t *testing.T) {
	if os.Getenv("TT_JUNIT_INTEGRATION") == "" {
		t.Skip("set TT_JUNIT_INTEGRATION to run Gradle integration")
	}
	dir := t.TempDir()
	files := map[string]string{
		"settings.gradle": "rootProject.name = 'tt-platform'",
		"build.gradle": `plugins { id 'java'; id 'org.jetbrains.kotlin.jvm' version '2.2.10' }
repositories { mavenCentral() }
dependencies {
 testImplementation 'org.junit.jupiter:junit-jupiter-api:5.10.1'
 testRuntimeOnly 'org.junit.jupiter:junit-jupiter-engine:5.10.1'
 testRuntimeOnly 'org.junit.platform:junit-platform-launcher:1.10.1'
 testImplementation 'io.kotest:kotest-runner-junit5-jvm:5.9.1'
}
test { useJUnitPlatform() }`,
		"src/test/java/demo/Example.java": `package demo;
import org.junit.jupiter.api.Test;
import static org.junit.jupiter.api.Assertions.*;
public class Example {
 @Test void works() { assertTrue(true); }
 @Test void fails() { fail("expected failure"); }
}`,
		"src/test/kotlin/demo/ExampleSpec.kt": `package demo
import io.kotest.core.spec.style.FunSpec
class ExampleSpec : FunSpec({
 test("kotest works") { check(true) }
 test("kotest fails") {
   error("expected Kotlin failure")
 }
})`,
	}
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a := New()
	var events []event.Event
	emit := func(e event.Event) {
		events = append(events, e)
		if e.Type == event.TypeOutput {
			t.Log(e.Text)
		}
	}
	if err := a.Discover(ctx, dir, emit); err != nil {
		t.Fatal(err)
	}
	var javaID string
	for _, e := range events {
		if e.NodeKind == event.KindTest && e.Name == "works()" {
			javaID = e.NodeID
			requireSource(t, e.Location, filepath.Join(dir, "src/test/java/demo/Example.java"), 5)
		}
		if e.Type == event.TypeNodeFinished {
			t.Fatal("discovery ran tests")
		}
	}
	if javaID == "" {
		t.Fatalf("Jupiter test not discovered: %+v", events)
	}
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{}, emit); err != nil {
		t.Fatal(err)
	}
	var pass, fail, kotest, kotestFail bool
	names := map[string]string{}
	for _, e := range events {
		if e.Type == event.TypeNodeDiscovered {
			names[e.NodeID] = e.Name
			if e.Name == "kotest works" {
				requireSource(t, e.Location, filepath.Join(dir, "src/test/kotlin/demo/ExampleSpec.kt"), 4)
				loc, ok := a.Locate(e.NodeID)
				if !ok {
					t.Fatal("Kotest source not cached")
				}
				requireSource(t, &loc, filepath.Join(dir, "src/test/kotlin/demo/ExampleSpec.kt"), 4)
			}
		}
		if e.NodeID == javaID && e.Status == event.StatusPass {
			pass = true
		}
		if names[e.NodeID] == "fails()" && e.Status == event.StatusFail && e.Failure != nil {
			fail = true
			if len(e.Failure.Frames) == 0 || e.Failure.Frames[0].Line != 6 || filepath.Base(e.Failure.Frames[0].File) != "Example.java" {
				t.Fatalf("missing Java failure frame: %+v", e.Failure)
			}
		}
		if names[e.NodeID] == "kotest fails" && e.Status == event.StatusFail && e.Failure != nil {
			kotestFail = true
			if len(e.Failure.Frames) == 0 {
				t.Fatalf("missing Kotest failure frames: %+v", e.Failure)
			}
			frame := e.Failure.Frames[0]
			requireSource(t, &event.Location{File: frame.File, Line: frame.Line}, filepath.Join(dir, "src/test/kotlin/demo/ExampleSpec.kt"), 6)
		}
		if names[e.NodeID] == "kotest works" && e.Status == event.StatusPass {
			kotest = true
		}
	}
	if !pass || !fail || !kotest || !kotestFail {
		t.Fatalf("Jupiter pass=%v fail=%v Kotest pass=%v fail=%v; events=%+v", pass, fail, kotest, kotestFail, events)
	}
}
