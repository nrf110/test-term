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
		"", "suite\x00line", "suite\x01line", "suite\x1bline", "suite\ufffeline", "suite\uffffline",
		"\ue000", "\ue000\U00010001", "suite&#1;line", `suite\u0001line`,
	}
	lines := []string{`import {describe,test,expect} from "bun:test";`}
	type declaration struct {
		name    string
		kind    event.Kind
		line    int
		failure string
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
		emptyLine := len(lines) + 1
		lines = append(lines, `describe("", () => {`)
		testLine := len(lines) + 1
		lines = append(lines, fmt.Sprintf("test(%s, () => expect(1).toBe(1));", quoted), "});", "});", "});")
		suiteID := childIdentity("bun:titles.test.ts", "suite", title, suiteLine, 1)
		nestedID := childIdentity(suiteID, "suite", "inner\r\n\t&\"suite", nestedLine, 1)
		emptyID := childIdentity(nestedID, "suite", "", emptyLine, 1)
		testID := childIdentity(emptyID, "test", title, testLine, 1)
		want[suiteID] = declaration{name: title, kind: event.KindSuite, line: suiteLine}
		want[nestedID] = declaration{name: "inner\r\n\t&\"suite", kind: event.KindSuite, line: nestedLine}
		want[emptyID] = declaration{kind: event.KindSuite, line: emptyLine}
		want[testID] = declaration{name: title, kind: event.KindTest, line: testLine}
	}
	failures := []string{"unsafe failure [\x00]", "unsafe failure [\x01]", "unsafe failure [\x1b]"}
	for _, message := range failures {
		quoted, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		line := len(lines) + 1
		lines = append(lines, fmt.Sprintf("test(%s, () => { throw new Error(%s); });", quoted, quoted))
		id := childIdentity("bun:titles.test.ts", "test", message, line, 1)
		want[id] = declaration{name: message, kind: event.KindTest, line: line, failure: message}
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
			status := event.StatusPass
			if expected.failure != "" {
				status = event.StatusFail
			}
			if node == nil || node.Name != expected.name || node.Kind != expected.kind || node.Status != status {
				t.Fatalf("run %d changed title or stable identity %q: %+v", attempt+1, id, node)
			}
			if expected.failure != "" && (node.Failure == nil || !strings.Contains(node.Failure.Message, expected.failure)) {
				t.Fatalf("run %d lost native unsafe failure text: %+v", attempt+1, node.Failure)
			}
			loc, ok := a.Locate(id)
			if !ok || loc.File != filepath.Join(dir, "titles.test.ts") || loc.Line != expected.line {
				t.Fatalf("run %d changed title source %q: %+v", attempt+1, id, loc)
			}
		}
		if nodes := collectNodes(session); len(nodes) != len(want)+1 {
			t.Fatalf("run %d created unexpected or duplicate identities: %+v", attempt+1, nodes)
		}
		if summary := session.Summary(); summary.Total != len(titles)+len(failures) || summary.Passed != len(titles) || summary.Failed != len(failures) || summary.Skipped != 0 {
			t.Fatalf("run %d title results: %+v", attempt+1, summary)
		}
	}
}
