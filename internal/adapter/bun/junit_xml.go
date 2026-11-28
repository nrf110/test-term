package bun

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Bun 1.3.5 writes XML-forbidden controls as both references and literals.
// Encode only those known invalid XML characters, not invalid Unicode, syntax,
// or unsupported entities. The private-use prefix is itself escaped, including
// numeric references to it, so legal titles can never collide with unsafe ones.
const junitXMLPrefix = '\ue000'

func forbiddenJUnitRune(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0xfffe || r == 0xffff
}

// A negative rune with a nonzero width is a syntactically complete reference
// to an invalid Unicode scalar. encoding/xml can replace surrogate references
// with U+FFFD, so reject those explicitly rather than accepting changed names.
func junitNumericReference(data []byte) (rune, int) {
	if len(data) < 4 || data[0] != '&' || data[1] != '#' {
		return 0, 0
	}
	base, start := rune(10), 2
	if data[start] == 'x' {
		base, start = 16, 3
	}
	end := start
	var value rune
	outOfRange := false
	for end < len(data) && data[end] != ';' {
		c := data[end]
		var digit rune
		switch {
		case c >= '0' && c <= '9':
			digit = rune(c - '0')
		case base == 16 && c >= 'a' && c <= 'f':
			digit = rune(c-'a') + 10
		case base == 16 && c >= 'A' && c <= 'F':
			digit = rune(c-'A') + 10
		default:
			return 0, 0
		}
		if !outOfRange {
			value = value*base + digit
			outOfRange = value > utf8.MaxRune
		}
		end++
	}
	if end == start || end == len(data) {
		return 0, 0
	}
	if outOfRange || value >= 0xd800 && value <= 0xdfff {
		return -1, end + 1
	}
	return value, end + 1
}

func normalizeJUnitXML(data []byte) ([]byte, bool, error) {
	// The ordinary well-formed path keeps the original byte slice, even if it
	// contains the legal prefix. No builder or report-sized copy is needed.
	unsafe, err := scanJUnitXML(data, nil)
	if err != nil {
		return nil, false, err
	}
	if !unsafe {
		return data, false, nil
	}

	var out bytes.Buffer
	last := 0
	replace := func(i, size int, r rune) {
		out.Write(data[last:i])
		out.WriteRune(junitXMLPrefix)
		if r == junitXMLPrefix {
			out.WriteRune(junitXMLPrefix)
		} else {
			out.WriteRune(r + 0x10000)
		}
		last = i + size
	}
	if _, err := scanJUnitXML(data, replace); err != nil {
		return nil, false, err
	}
	out.Write(data[last:])
	return out.Bytes(), true, nil
}

// With no replacement callback, stop when normalization becomes necessary.
func scanJUnitXML(data []byte, replace func(i, size int, r rune)) (bool, error) {
	inTag, quote := false, byte(0)
	for i := 0; i < len(data); {
		if !inTag && data[i] == '<' {
			// References inside CDATA are literal text. Comments and processing
			// instructions are not report values and remain strictly validated.
			if bytes.HasPrefix(data[i:], []byte("<![CDATA[")) {
				end := bytes.Index(data[i+9:], []byte("]]>"))
				if end < 0 {
					break
				}
				end += i + 9
				for i += 9; i < end; {
					r, size := utf8.DecodeRune(data[i:])
					if forbiddenJUnitRune(r) || replace != nil && r == junitXMLPrefix {
						if replace == nil {
							return true, nil
						}
						replace(i, size, r)
					}
					i += size
				}
				i = end + 3
				continue
			}
			terminator := ""
			if bytes.HasPrefix(data[i:], []byte("<!--")) {
				terminator = "-->"
			} else if bytes.HasPrefix(data[i:], []byte("<?")) {
				terminator = "?>"
			}
			if terminator != "" {
				end := bytes.Index(data[i:], []byte(terminator))
				if end < 0 {
					break
				}
				end += i + len(terminator)
				for i < end {
					r, size := utf8.DecodeRune(data[i:end])
					if r == utf8.RuneError && size == 1 || forbiddenJUnitRune(r) {
						return false, fmt.Errorf("invalid XML character in Bun JUnit comment or processing instruction")
					}
					i += size
				}
				continue
			}
			inTag = true
		} else if inTag && quote == 0 {
			switch data[i] {
			case '\'', '"':
				quote = data[i]
			case '>':
				inTag = false
			}
			i++
			continue
		} else if inTag && data[i] == quote {
			quote = 0
			i++
			continue
		}
		if !inTag || quote != 0 {
			r, size := utf8.DecodeRune(data[i:])
			if r == '&' {
				if ref, n := junitNumericReference(data[i:]); n > 0 {
					if ref < 0 {
						return false, fmt.Errorf("invalid Unicode scalar in Bun JUnit reference %q", data[i:i+n])
					}
					if forbiddenJUnitRune(ref) || ref == junitXMLPrefix {
						r, size = ref, n
					}
				}
			}
			if forbiddenJUnitRune(r) || replace != nil && r == junitXMLPrefix {
				if replace == nil {
					return true, nil
				}
				replace(i, size, r)
			}
			i += size
		} else {
			i++
		}
	}
	return false, nil
}

func decodeNativeJUnit(data []byte, report any) (bool, error) {
	data, encoded, err := normalizeJUnitXML(data)
	if err != nil {
		return false, err
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if err := decoder.DecodeElement(report, &token); err != nil {
				return false, err
			}
		case xml.Comment, xml.ProcInst:
			continue
		case xml.CharData:
			if len(bytes.Trim(token, " \t\r\n")) == 0 {
				continue
			}
			return false, fmt.Errorf("unexpected content before Bun JUnit report")
		default:
			return false, fmt.Errorf("unexpected content before Bun JUnit report")
		}
		break
	}
	// Decode must consume the whole report, not silently accept another root
	// or a truncated trailing element after an otherwise valid testsuites.
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return encoded, nil
		}
		if err != nil {
			return false, err
		}
		switch token := token.(type) {
		case xml.Comment, xml.ProcInst:
			continue
		case xml.CharData:
			if len(bytes.Trim(token, " \t\r\n")) == 0 {
				continue
			}
		}
		return false, fmt.Errorf("unexpected content after Bun JUnit report")
	}
}

func restoreJUnitString(value string) string {
	i := strings.IndexRune(value, junitXMLPrefix)
	if i < 0 {
		return value
	}
	var out strings.Builder
	out.WriteString(value[:i])
	pending := false
	for _, r := range value[i:] {
		if pending {
			if r != junitXMLPrefix {
				r -= 0x10000
			}
			out.WriteRune(r)
			pending = false
		} else if r == junitXMLPrefix {
			pending = true
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func restoreJUnitSuite(suite *junitSuite) {
	suite.Name = restoreJUnitString(suite.Name)
	suite.File = restoreJUnitString(suite.File)
	for i := range suite.Suites {
		restoreJUnitSuite(&suite.Suites[i])
	}
	for i := range suite.Cases {
		c := &suite.Cases[i]
		c.Name = restoreJUnitString(c.Name)
		c.File = restoreJUnitString(c.File)
		for _, failure := range []*junitFailure{c.Failure, c.Error} {
			if failure != nil {
				failure.Type = restoreJUnitString(failure.Type)
				failure.Message = restoreJUnitString(failure.Message)
				failure.Text = restoreJUnitString(failure.Text)
			}
		}
	}
}
