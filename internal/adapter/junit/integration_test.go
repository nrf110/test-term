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
class ExampleSpec : FunSpec({ test("kotest works") { check(true) } })`,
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
	var pass, fail, kotest bool
	names := map[string]string{}
	for _, e := range events {
		if e.Type == event.TypeNodeDiscovered {
			names[e.NodeID] = e.Name
		}
		if e.NodeID == javaID && e.Status == event.StatusPass {
			pass = true
		}
		if e.Status == event.StatusFail && e.Failure != nil {
			fail = true
		}
		if names[e.NodeID] == "kotest works" && e.Status == event.StatusPass {
			kotest = true
		}
	}
	if !pass || !fail || !kotest {
		t.Fatalf("Jupiter pass=%v fail=%v Kotest pass=%v; events=%+v", pass, fail, kotest, events)
	}
}
