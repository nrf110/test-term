package bun

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

func TestNativeJUnitXMLPreservesUnsafeReportValues(t *testing.T) {
	var report struct {
		XMLName xml.Name     `xml:"testsuites"`
		Suites  []junitSuite `xml:"testsuite"`
	}
	data := `<testsuites><testsuite name="suite&#0;` + "\x00" + `&amp;#1;" file="a` + "\x01\ue000" + `.test.ts"><testcase name="&#x1;&#1;` + "\x01\ue000\U00010001" + `&amp;#1;" line="7" time="0.125"><failure type="Assertion` + "\x1b" + `Error" message="&#27;` + "\x1b" + ` &lt;&amp;&quot;&apos; &#13;` + "\r\n" + `"><![CDATA[&#1;` + "\x00\x01\x1b\ufffe\uffff\ue000\U00010001\r\n" + `]]>&amp;#1;&#1;</failure></testcase></testsuite></testsuites>`
	encoded, err := decodeNativeJUnit([]byte(data), &report)
	if err != nil {
		t.Fatal(err)
	}
	if encoded {
		for i := range report.Suites {
			restoreJUnitSuite(&report.Suites[i])
		}
	}
	suite := report.Suites[0]
	c := suite.Cases[0]
	if suite.Name != "suite\x00\x00&#1;" || suite.File != "a\x01\ue000.test.ts" || c.Name != "\x01\x01\x01\ue000\U00010001&#1;" || c.Line != 7 || c.Time != 0.125 || c.status() != event.StatusFail {
		t.Fatalf("report values changed: suite=%+v case=%+v", suite, c)
	}
	if c.Failure.Type != "Assertion\x1bError" || c.Failure.Message != "\x1b\x1b <&\"' \r\n" || c.Failure.Text != "&#1;\x00\x01\x1b\ufffe\uffff\ue000\U00010001\n&#1;\x01" {
		t.Fatalf("failure text changed: %+v", c.Failure)
	}
}

func TestNativeJUnitXMLKeepsLegalSentinelsAndLiteralReferences(t *testing.T) {
	for _, text := range []string{"\ue000\U00010001", "&#57344;&#65537;", "&amp;#1;", "<![CDATA[&#1;\ue000\U00010001]]>"} {
		var report struct {
			Suites []junitSuite `xml:"testsuite"`
		}
		data := `<testsuites><testsuite><testcase><failure>` + text + `</failure></testcase></testsuite></testsuites>`
		encoded, err := decodeNativeJUnit([]byte(data), &report)
		if err != nil {
			t.Fatal(err)
		}
		if encoded {
			for i := range report.Suites {
				restoreJUnitSuite(&report.Suites[i])
			}
		}
		want := "\ue000\U00010001"
		if text == "&amp;#1;" {
			want = "&#1;"
		} else if strings.HasPrefix(text, "<![CDATA[") {
			want = "&#1;\ue000\U00010001"
		}
		if got := report.Suites[0].Cases[0].Failure.Text; got != want {
			t.Fatalf("literal %q decoded as %q, want %q", text, got, want)
		}
	}
}

func TestNativeJUnitXMLPreservesLiteralInvalidReferencesInCDATA(t *testing.T) {
	for _, name := range []string{"ordinary", "&#1;\x01"} {
		var report struct {
			Suites []junitSuite `xml:"testsuite"`
		}
		const literal = "&#55296;&#x110000;&#4294967296;"
		data := `<testsuites><testsuite><testcase name="` + name + `"><failure><![CDATA[` + literal + `]]></failure></testcase></testsuite></testsuites>`
		encoded, err := decodeNativeJUnit([]byte(data), &report)
		if err != nil {
			t.Fatal(err)
		}
		if encoded {
			for i := range report.Suites {
				restoreJUnitSuite(&report.Suites[i])
			}
		}
		if got := report.Suites[0].Cases[0].Failure.Text; got != literal {
			t.Fatalf("CDATA references changed: got %q, want %q", got, literal)
		}
	}
}

func TestNativeJUnitXMLRejectsMalformedUnsafeReports(t *testing.T) {
	prefix := `<testsuites><testsuite file="a.test.ts"><testcase name="&#1;` + "\x01" + `" line="2">`
	suffix := `</testcase></testsuite></testsuites>`
	for _, bad := range []string{
		`&unsupported;`, `&#-1;`, `&#x;`, `&#X1;`, `&#1`, `&#x110000;`, `&#55296;`, `&#xD800;`, `&#56320;`, `&#4294967296;`,
		"\xff", `<failure message="unterminated/>`, `<![CDATA[not terminated`, `<failure></error>`,
	} {
		for _, head := range []string{prefix, `<testsuites><testsuite file="a.test.ts"><testcase name="ordinary" line="2">`} {
			var report struct {
				XMLName xml.Name `xml:"testsuites"`
			}
			if _, err := decodeNativeJUnit([]byte(head+bad+suffix), &report); err == nil {
				t.Fatalf("malformed report accepted: %q", bad)
			}
		}
	}
	for _, tail := range []string{`<testsuites/>`, `<truncated`, "\xff", `unexpected text`, "\u00a0"} {
		var report struct {
			XMLName xml.Name `xml:"testsuites"`
		}
		if _, err := decodeNativeJUnit([]byte(`<testsuites/>`+tail), &report); err == nil {
			t.Fatalf("malformed report tail accepted: %q", tail)
		}
	}
	for _, prefix := range []string{"unexpected text", "\x01", "\u00a0", "\xff"} {
		var report struct {
			XMLName xml.Name `xml:"testsuites"`
		}
		if _, err := decodeNativeJUnit([]byte(prefix+`<testsuites/>`), &report); err == nil {
			t.Fatalf("malformed report prefix accepted: %q", prefix)
		}
	}
}

func TestNativeJUnitXMLRejectsInvalidCommentAndProcessingInstructionCharacters(t *testing.T) {
	for _, name := range []string{"ordinary", "&#1;"} {
		head := `<testsuites><testsuite><testcase name="` + name + `">`
		const tail = `</testcase></testsuite></testsuites>`
		for _, bad := range []string{"\xff", "\xed\xa0\x80", "\xc0\x80", "\x00", "\x01", "\x1b", "\ufffe", "\uffff"} {
			for _, markup := range []string{"<!--" + bad + "-->", "<?bun " + bad + "?>"} {
				for _, data := range []string{markup + head + tail, head + markup + tail, head + tail + markup} {
					var report struct {
						XMLName xml.Name     `xml:"testsuites"`
						Suites  []junitSuite `xml:"testsuite"`
					}
					if _, err := decodeNativeJUnit([]byte(data), &report); err == nil {
						t.Fatalf("malformed report accepted: %q", data)
					}
				}
			}
		}
	}
}

func TestNativeJUnitXMLTreatsCommentAndProcessingInstructionReferencesAsLiteral(t *testing.T) {
	const literal = "&#0;&#1;&#55296;&#x110000;&#4294967296;&#xE000;&unsupported;\t\r\n\ufffd\ue000"
	for _, tc := range []struct {
		name    string
		want    string
		encoded bool
	}{
		{"\ue000\U00010001", "\ue000\U00010001", false},
		{"\ue000&#1;", "\ue000\x01", true},
	} {
		head := `<testsuites><testsuite><testcase name="` + tc.name + `">`
		const tail = `</testcase></testsuite></testsuites>`
		for _, markup := range []string{"<!--" + literal + "-->", "<?bun " + literal + "?>"} {
			data := markup + head + markup + tail + markup
			var report struct {
				Suites []junitSuite `xml:"testsuite"`
			}
			encoded, err := decodeNativeJUnit([]byte(data), &report)
			if err != nil {
				t.Fatalf("literal references rejected: %v", err)
			}
			if encoded != tc.encoded {
				t.Fatalf("encoded = %t, want %t for %q", encoded, tc.encoded, data)
			}
			if encoded {
				restoreJUnitSuite(&report.Suites[0])
			}
			if got := report.Suites[0].Cases[0].Name; got != tc.want {
				t.Fatalf("case name = %q, want %q", got, tc.want)
			}
		}
	}
}
