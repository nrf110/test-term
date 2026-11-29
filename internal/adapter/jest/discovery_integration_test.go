package jest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func TestDiscoverFileBackedProjects(t *testing.T) {
	fixture := requireRunFixture(t)
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js not installed")
	}
	root := t.TempDir()
	if err := os.Symlink(filepath.Join(fixture, "node_modules"), filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	writeJestTestFile(t, root, "package.json", `{"name":"file-backed-projects","private":true}`)
	writeJestTestFile(t, root, "jest.config.cjs", `
console.log('root config loaded', {projects: []});
process.stdout.write('config info without newline: ');
module.exports = {
  projects: ['<rootDir>/a', '<rootDir>/b/jest.config.cjs', '<rootDir>/c'],
  filter: '<rootDir>/filter.cjs',
  skipFilter: true,
};`)
	writeJestTestFile(t, root, "filter.cjs", `module.exports = () => { throw new Error('skipFilter was lost'); };`)
	for _, name := range []string{"a", "b", "c"} {
		displayName := ""
		if name != "a" {
			displayName = "displayName: 'duplicate',"
		}
		writeJestTestFile(t, root, filepath.Join(name, "jest.config.cjs"), `
console.log('child config `+name+` loaded');
module.exports = {
  `+displayName+`
  rootDir: 'src',
  testMatch: ['<rootDir>/`+name+`.custom.cjs'],
  setupFiles: ['<rootDir>/setup.cjs'],
};`)
		writeJestTestFile(t, root, filepath.Join(name, "src", "setup.cjs"), `global.projectName = '`+name+`';`)
		writeJestTestFile(t, root, filepath.Join(name, "src", name+".custom.cjs"), `test('configured project', () => expect(global.projectName).toBe('`+name+`'));`)
		writeJestTestFile(t, root, filepath.Join(name, "src", "unmatched.test.cjs"), `throw new Error('unexpected default testMatch');`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	projects, err := resolveProjects(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 3 {
		t.Fatalf("expected 3 file-backed projects, got %+v", projects)
	}
	want := make(map[string]string, len(projects))
	for _, p := range projects {
		name := filepath.Base(filepath.Dir(p.RootDir))
		if name != "a" && name != "b" && name != "c" {
			t.Fatalf("unexpected project root %q", p.RootDir)
		}
		want[fileNodeID(p.ID, filepath.Join(p.RootDir, name+".custom.cjs"))] = projectNodeID(p.ID)
	}
	if len(want) != 3 {
		t.Fatalf("duplicate project identities: %+v", projects)
	}
	var selected string
	if err := a.Discover(ctx, root, func(e event.Event) {
		if e.NodeKind != event.KindFile {
			return
		}
		parent, ok := want[e.NodeID]
		if !ok || e.ParentID != parent {
			t.Errorf("unexpected file discovered: %+v", e)
			return
		}
		delete(want, e.NodeID)
		if e.Name == "b.custom.cjs" {
			selected = e.NodeID
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(want) != 0 || selected == "" {
		t.Fatalf("missing project files: %v", want)
	}
	n, valid := splitNodeID(selected)
	if !valid {
		t.Fatalf("invalid file node ID %q", selected)
	}
	testID := testNodeID(n.Project, n.File, nil, "configured project")
	passed := false
	if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{selected}}, func(e event.Event) {
		node, valid := splitNodeID(e.NodeID)
		if e.Type == event.TypeNodeFinished && valid && node.Kind == event.KindTest {
			if e.NodeID != testID || e.Status != event.StatusPass {
				t.Errorf("unexpected test result: %+v", e)
			}
			passed = passed || e.NodeID == testID && e.Status == event.StatusPass
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !passed {
		t.Fatal("selected file-backed project did not pass with its own setupFiles")
	}
}
