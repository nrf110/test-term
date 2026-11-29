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

const mavenFixturePOM = `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>demo</groupId><artifactId>example</artifactId><version>1</version>
  <properties><maven.compiler.release>11</maven.compiler.release></properties>
  <dependencyManagement><dependencies><dependency><groupId>org.junit</groupId><artifactId>junit-bom</artifactId><version>5.10.1</version><type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement>
  <dependencies>
    <dependency><groupId>org.junit.jupiter</groupId><artifactId>junit-jupiter</artifactId><version>5.10.1</version><scope>test</scope></dependency>
    <dependency><groupId>io.kotest</groupId><artifactId>kotest-runner-junit5-jvm</artifactId><version>5.9.1</version><scope>test</scope></dependency>
  </dependencies>
  <build><directory>${project.basedir}/out</directory><plugins>
    <plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-compiler-plugin</artifactId><version>3.13.0</version></plugin>
    <plugin><groupId>org.jetbrains.kotlin</groupId><artifactId>kotlin-maven-plugin</artifactId><version>1.9.20</version>
      <executions><execution><id>test-compile</id><phase>test-compile</phase><goals><goal>test-compile</goal></goals></execution></executions>
      <configuration><jvmTarget>11</jvmTarget><sourceDirs><sourceDir>${project.basedir}/src/test/kotlin</sourceDir></sourceDirs></configuration>
    </plugin>
    <plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-surefire-plugin</artifactId><version>3.2.5</version>
      <configuration><reportsDirectory>${project.build.directory}/unit-reports</reportsDirectory><includes><include>**/*Spec.java</include></includes></configuration>
    </plugin>
    <plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-failsafe-plugin</artifactId><version>3.2.5</version>
      <executions><execution><goals><goal>integration-test</goal><goal>verify</goal></goals></execution></executions>
    </plugin>
  </plugins></build>
</project>`

func writeMavenFixture(t *testing.T, dir, name, data string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDetectMavenPlatform(t *testing.T) {
	dir := t.TempDir()
	writeMavenFixture(t, dir, "pom.xml", mavenFixturePOM)
	child := filepath.Join(dir, "src", "test")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if d, ok := New().Detect(child); !ok || d.RootDir != dir {
		t.Fatalf("Maven detection: %+v %v", d, ok)
	}
	writeMavenFixture(t, dir, "pom.xml", `<project><dependencies><dependency><groupId>junit</groupId><artifactId>junit</artifactId></dependency></dependencies></project>`)
	if _, ok := New().Detect(dir); ok {
		t.Fatal("JUnit 4 POM detected as JUnit Platform")
	}
}

func TestRealMavenPlatform(t *testing.T) {
	if os.Getenv("TT_MAVEN_INTEGRATION") == "" {
		t.Skip("set TT_MAVEN_INTEGRATION to run Maven integration")
	}
	dir := t.TempDir()
	writeMavenFixture(t, dir, "pom.xml", `<project><modelVersion>4.0.0</modelVersion><groupId>demo</groupId><artifactId>reactor</artifactId><version>1</version><packaging>pom</packaging><modules><module>app</module></modules></project>`)
	module := filepath.Join(dir, "app")
	writeMavenFixture(t, module, "pom.xml", mavenFixturePOM)
	if d, ok := New().Detect(module); !ok || d.RootDir != dir {
		t.Fatalf("reactor detection: %+v %v", d, ok)
	}
	writeMavenFixture(t, module, "src/test/java/demo/ExampleSpec.java", `package demo;
import org.junit.jupiter.api.Test;
import static org.junit.jupiter.api.Assertions.*;
public class ExampleSpec {
 @Test void passes() { assertTrue(true); }
 @Test void fails() { fail("expected failure"); }
}`)
	writeMavenFixture(t, module, "src/test/java/demo/ExampleIT.java", `package demo;
import org.junit.jupiter.api.Test;
public class ExampleIT { @Test void integration() {} }`)
	writeMavenFixture(t, module, "src/test/kotlin/demo/KotlinSpec.kt", `package demo
import io.kotest.core.spec.style.FunSpec
class KotlinSpec : FunSpec({ test("kotest works") { check(true) } })`)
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
	var spec, integration, kotest string
	for _, e := range events {
		if e.Name == "demo.ExampleSpec" {
			spec = e.NodeID
			requireSource(t, e.Location, filepath.Join(module, "src/test/java/demo/ExampleSpec.java"), 4)
		}
		if e.Name == "demo.ExampleIT" {
			integration = e.NodeID
		}
		if e.Name == "demo.KotlinSpec" {
			kotest = e.NodeID
			requireSource(t, e.Location, filepath.Join(module, "src/test/kotlin/demo/KotlinSpec.kt"), 3)
		}
		if e.Type == event.TypeNodeFinished {
			t.Fatal("discovery emitted result")
		}
	}
	if spec == "" || integration == "" || kotest == "" {
		t.Fatalf("discovered unit=%q integration=%q kotest=%q", spec, integration, kotest)
	}
	if _, err := os.Stat(filepath.Join(module, "out", "unit-reports")); !os.IsNotExist(err) {
		t.Fatalf("discovery ran unit tests: %v", err)
	}
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{}, emit); err != nil {
		t.Fatal(err)
	}
	var pass, fail, it, kotestPass bool
	var failedID string
	parents := map[string]string{}
	for _, e := range events {
		if e.Type == event.TypeNodeDiscovered {
			parents[e.NodeID] = e.ParentID
			if e.ParentID == spec && e.Name == "passes" {
				requireSource(t, e.Location, filepath.Join(module, "src/test/java/demo/ExampleSpec.java"), 5)
			}
			if e.ParentID == kotest {
				requireSource(t, e.Location, filepath.Join(module, "src/test/kotlin/demo/KotlinSpec.kt"), 3)
			}
		}
		if e.Status == event.StatusPass && parents[e.NodeID] == spec {
			pass = true
		}
		if e.Status == event.StatusFail && parents[e.NodeID] == spec && e.Failure != nil {
			fail = true
			failedID = e.NodeID
			if len(e.Failure.Frames) == 0 {
				t.Fatalf("missing Maven failure frames: %+v", e.Failure)
			}
			frame := e.Failure.Frames[0]
			requireSource(t, &event.Location{File: frame.File, Line: frame.Line}, filepath.Join(module, "src/test/java/demo/ExampleSpec.java"), 6)
		}
		if e.Status == event.StatusPass && parents[e.NodeID] == integration {
			it = true
		}
		if e.Status == event.StatusPass && parents[e.NodeID] == kotest {
			kotestPass = true
		}
	}
	if !pass || !fail || !it || !kotestPass {
		t.Fatalf("unit pass=%v fail=%v integration pass=%v Kotest pass=%v", pass, fail, it, kotestPass)
	}
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{failedID}}, emit); err != nil {
		t.Fatal(err)
	}
	var rerun bool
	for _, e := range events {
		if e.NodeID == failedID && e.Status == event.StatusFail {
			rerun = true
		}
		if e.NodeID == integration || e.ParentID == integration || e.NodeID == kotest || e.ParentID == kotest {
			t.Fatal("selected unit run reported unrelated results")
		}
	}
	if !rerun {
		t.Fatal("selected failure not rerun")
	}
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{integration}}, emit); err != nil {
		t.Fatal(err)
	}
	it = false
	for _, e := range events {
		if e.Type == event.TypeNodeDiscovered && e.ParentID == integration {
			it = true
		}
		if e.NodeID == spec || e.ParentID == spec || e.NodeID == kotest || e.ParentID == kotest {
			t.Fatal("selected integration run executed unit tests")
		}
	}
	if !it {
		t.Fatal("selected integration test not rerun")
	}
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{kotest}}, emit); err != nil {
		t.Fatal(err)
	}
	kotestPass = false
	for _, e := range events {
		if e.Type == event.TypeNodeDiscovered {
			parents[e.NodeID] = e.ParentID
		}
		if e.Status == event.StatusPass && parents[e.NodeID] == kotest {
			kotestPass = true
		}
		if e.NodeID == spec || e.ParentID == spec || e.NodeID == integration || e.ParentID == integration {
			t.Fatal("selected Kotest run reported unrelated tests")
		}
	}
	if !kotestPass {
		t.Fatal("selected Kotest spec did not pass")
	}
}
