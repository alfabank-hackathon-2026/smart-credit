package documentanalysis

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

const bodyElement = "body"

// Use Tika's XHTML body, excluding descriptive metadata. Keep one table row per source
// line, including empty cells so a debit cannot shift into the credit column.
func tikaBody(source string) (string, bool, error) {
	return decodeTikaBody(strings.NewReader(source))
}

func decodeTikaBody(source io.Reader) (string, bool, error) {
	d := xml.NewDecoder(source)
	var content, cell strings.Builder
	var cells []string
	var inBody, sawBody, inCell, ocr bool
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if !inBody && name == "meta" && strings.HasPrefix(xmlAttribute(t, "name"), "X-TIKA:EXCEPTION:") {
				return "", false, errors.New("incomplete extractor content")
			}
			if name == bodyElement {
				inBody = true
				sawBody = true
			}
			if !inBody {
				continue
			}
			for _, attr := range t.Attr {
				if attr.Name.Local == "class" {
					if attr.Value == "embedded" {
						if err := d.Skip(); err != nil {
							return "", false, err
						}
						break
					}
					if attr.Value == "ocr" {
						ocr = true
					}
				}
			}
			switch name {
			case "tr":
				cells = []string{}
			case "td", "th":
				inCell = true
				cell.Reset()
			case "br", "p", "div", "li", "h1", "h2", "h3":
				if inCell {
					cell.WriteByte(' ')
				} else {
					content.WriteByte('\n')
				}
			}
		case xml.CharData:
			if !inBody {
				continue
			}
			if inCell {
				cell.Write(t)
			} else if cells == nil {
				content.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case bodyElement:
				inBody = false
			case "td", "th":
				cells = append(cells, strings.Join(strings.Fields(cell.String()), " "))
				inCell = false
			case "tr":
				content.WriteByte('\n')
				content.WriteString(strings.Join(cells, " | "))
				content.WriteByte('\n')
				cells = nil
			}
		}
	}
	if !sawBody {
		return "", false, errors.New("missing extractor body")
	}
	var lines []string
	for line := range strings.SplitSeq(content.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n"), ocr, nil
}

func xmlAttribute(t xml.StartElement, name string) string {
	for _, attr := range t.Attr {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}
