package bun

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealBunControlWhitespaceTitlesAndStableRerun(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	titles := []string{
		"suite\nline", "\nsuite\nline", "suite\tline", "suite\rline", "suite\r\nline",
		"suite\r\n\tline\nend", "suite\n&\tline\r\"end", "suite line", "suiteline",
		`suite\nline`, "suite&#10;line", "&#10;", "quotes\"'<>",
	}
	lines := []string{`import {describe,test,expect} from "bun:test";`}
	type declaration struct {
		name string
		kind event.Kind
		line int
	}
	want := map[string]declaration{}
	for _, title := range titles {
		quoted, err := json.Marshal(title)
		if err != nil {
			t.Fatal(err)
		}
		suiteLine := len(lines) + 1
		lines = append(lines, fmt.Sprintf("describe(%s, () => {", quoted))
		nestedLine := len(lines) + 1
		lines = append(lines, `describe("inner\r\n\t&\"suite", () => {`)
		testLine := len(lines) + 1
		lines = append(lines, fmt.Sprintf("test(%s, () => expect(1).toBe(1));", quoted), "});", "});")
		suiteID := childIdentity("bun:titles.test.ts", "suite", title, suiteLine, 1)
		nestedID := childIdentity(suiteID, "suite", "inner\r\n\t&\"suite", nestedLine, 1)
		testID := childIdentity(nestedID, "test", title, testLine, 1)
		want[suiteID] = declaration{title, event.KindSuite, suiteLine}
		want[nestedID] = declaration{"inner\r\n\t&\"suite", event.KindSuite, nestedLine}
		want[testID] = declaration{title, event.KindTest, testLine}
	}
	writeBunFiles(t, dir, map[string]string{
		"package.json":   `{"scripts":{"test":"bun test"}}`,
		"titles.test.ts": strings.Join(lines, "\n") + "\n",
	})
	a := New()
	session := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, session.Apply); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		if err := a.Run(ctx, dir, adapter.Selection{}, session.Apply); err != nil {
			t.Fatalf("run %d: %v", attempt+1, err)
		}
		if diagnostic := session.Get(runtimeID); diagnostic != nil {
			t.Fatalf("control titles created runtime diagnostic: %+v", diagnostic)
		}
		for id, expected := range want {
			node := session.Get(id)
			if node == nil || node.Name != expected.name || node.Kind != expected.kind || node.Status != event.StatusPass {
				t.Fatalf("run %d changed title or stable identity %q: %+v", attempt+1, id, node)
			}
			loc, ok := a.Locate(id)
			if !ok || loc.File != filepath.Join(dir, "titles.test.ts") || loc.Line != expected.line {
				t.Fatalf("run %d changed title source %q: %+v", attempt+1, id, loc)
			}
		}
		if nodes := collectNodes(session); len(nodes) != len(want)+1 {
			t.Fatalf("run %d created unexpected or duplicate identities: %+v", attempt+1, nodes)
		}
		if summary := session.Summary(); summary.Total != len(titles) || summary.Passed != len(titles) || summary.Failed != 0 || summary.Skipped != 0 {
			t.Fatalf("run %d title results: %+v", attempt+1, summary)
		}
	}
}
