package attach

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"
)

// maxUnpacked bounds what is read out of one document, which is compressed and
// could otherwise expand without limit.
const maxUnpacked = 8 << 20

// office returns the text of a .docx, .xlsx or .pptx file.
func office(data []byte) (string, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrUnsupported
	}
	files := map[string]*zip.File{}
	for _, f := range archive.File {
		files[f.Name] = f
	}
	budget := int64(maxUnpacked)
	open := func(name string) []byte {
		f := files[name]
		if f == nil || budget <= 0 {
			return nil
		}
		r, err := f.Open()
		if err != nil {
			return nil
		}
		defer r.Close()
		raw, _ := io.ReadAll(io.LimitReader(r, budget))
		budget -= int64(len(raw))
		return raw
	}
	// numbered lists prefix1.xml, prefix2.xml, … in numerical order.
	numbered := func(prefix string) []string {
		var numbers []int
		for name := range files {
			if rest, found := strings.CutPrefix(name, prefix); found {
				if n, err := strconv.Atoi(strings.TrimSuffix(rest, ".xml")); err == nil {
					numbers = append(numbers, n)
				}
			}
		}
		slices.Sort(numbers)
		var out []string
		for _, n := range numbers {
			out = append(out, prefix+strconv.Itoa(n)+".xml")
		}
		return out
	}

	var out strings.Builder
	switch {
	case files["word/document.xml"] != nil:
		paragraphs(&out, open("word/document.xml"))
	case files["ppt/presentation.xml"] != nil:
		for i, name := range numbered("ppt/slides/slide") {
			out.WriteString("--- Slide " + strconv.Itoa(i+1) + " ---\n")
			paragraphs(&out, open(name))
		}
	case files["xl/workbook.xml"] != nil:
		shared := sharedStrings(open("xl/sharedStrings.xml"))
		for i, name := range numbered("xl/worksheets/sheet") {
			out.WriteString("--- Sheet " + strconv.Itoa(i+1) + " ---\n")
			rows(&out, open(name), shared)
		}
	default:
		return "", ErrUnsupported // some other archive
	}
	return strings.TrimSpace(out.String()), nil
}

// paragraphs writes the text runs of a Word or PowerPoint part, one paragraph a line.
func paragraphs(out *strings.Builder, raw []byte) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	inText := false
	for {
		token, err := dec.Token()
		if err != nil {
			return
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				out.WriteByte('\t')
			case "br":
				out.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				out.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				out.Write(t)
			}
		}
	}
}

type richText struct {
	Text string   `xml:"t"`
	Runs []string `xml:"r>t"`
}

func (r richText) String() string { return r.Text + strings.Join(r.Runs, "") }

func sharedStrings(raw []byte) []string {
	var table struct {
		Items []richText `xml:"si"`
	}
	xml.Unmarshal(raw, &table)
	out := make([]string, len(table.Items))
	for i, item := range table.Items {
		out[i] = item.String()
	}
	return out
}

// rows writes a worksheet as "A1=value" cells, one row a line.
func rows(out *strings.Builder, raw []byte, shared []string) {
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Ref    string   `xml:"r,attr"`
				Type   string   `xml:"t,attr"`
				Value  string   `xml:"v"`
				Inline richText `xml:"is"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	xml.Unmarshal(raw, &sheet)
	for _, row := range sheet.Rows {
		var cells []string
		for _, c := range row.Cells {
			value := c.Value
			switch c.Type {
			case "s":
				if i, err := strconv.Atoi(c.Value); err == nil && i >= 0 && i < len(shared) {
					value = shared[i]
				}
			case "inlineStr":
				value = c.Inline.String()
			}
			if value != "" {
				cells = append(cells, c.Ref+"="+value)
			}
		}
		if len(cells) > 0 {
			out.WriteString(strings.Join(cells, "\t") + "\n")
		}
	}
}
