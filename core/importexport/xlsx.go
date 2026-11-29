package importexport

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/canonical"
	"github.com/bmeddeb/grove/core/workbook"
)

const (
	// MaxXLSXBytes is the maximum size of an XLSX archive.
	MaxXLSXBytes   = MaxDOCXBytes
	maxXLSXSheets  = 256
	maxXLSXCells   = 250_000
	maxXLSXRows    = 1_048_576
	maxXLSXCols    = 16_384
	maxXLSXText    = 32_767
	xlsxNS         = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	xlsxStrictNS   = "http://purl.oclc.org/ooxml/spreadsheetml/main"
	xlsxContentNS  = "http://schemas.openxmlformats.org/package/2006/content-types"
	xlsxMediaType  = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	xlsxRelAttrNS  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	xlsxStrictAttr = "http://purl.oclc.org/ooxml/officeDocument/relationships"
)

// ExportXLSX writes a workbook of scalar values in tab order. A formula cell
// contributes its cached value, just like a literal cell.
func ExportXLSX(e *workbook.Envelope) ([]byte, error) {
	projected, err := xlsxValueWorkbook(e)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := xlsxWriter{zip: zip.NewWriter(&buf), remaining: maxDOCXXMLBytes}
	w.part("[Content_Types].xml", docxHeader+`<Types xmlns="`+xlsxContentNS+`"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="`+xlsxMediaType+`sheet.main+xml"/>`)
	for i := range projected.Content.Sheets {
		w.write(`<Override PartName="/xl/worksheets/sheet` + strconv.Itoa(i+1) + `.xml" ContentType="` + xlsxMediaType + `worksheet+xml"/>`)
	}
	w.write("</Types>")
	w.part("_rels/.rels", docxHeader+`<Relationships xmlns="`+docxPkgRelNS+`"><Relationship Id="rId1" Type="`+docxRelNamespace+`officeDocument" Target="xl/workbook.xml"/></Relationships>`)
	w.part("xl/workbook.xml", docxHeader+`<workbook xmlns="`+xlsxNS+`" xmlns:r="`+xlsxRelAttrNS+`"><sheets>`)
	for i, s := range projected.Content.Sheets {
		id := strconv.Itoa(i + 1)
		w.write(`<sheet name="` + xmlEscape(xlsxEncodeText(s.Name)) + `" sheetId="` + id + `" r:id="rId` + id + `"/>`)
	}
	w.write("</sheets></workbook>")
	w.part("xl/_rels/workbook.xml.rels", docxHeader+`<Relationships xmlns="`+docxPkgRelNS+`">`)
	for i := range projected.Content.Sheets {
		id := strconv.Itoa(i + 1)
		w.write(`<Relationship Id="rId` + id + `" Type="` + docxRelNamespace + `worksheet" Target="worksheets/sheet` + id + `.xml"/>`)
	}
	w.write("</Relationships>")
	for i, sheet := range projected.Content.Sheets {
		w.part("xl/worksheets/sheet"+strconv.Itoa(i+1)+".xml", docxHeader+`<worksheet xmlns="`+xlsxNS+`"><sheetData>`)
		row := -1
		for _, cell := range sheet.Cells {
			if cell.Row != row {
				if row != -1 {
					w.write("</row>")
				}
				row = cell.Row
				w.write(`<row r="` + strconv.Itoa(row+1) + `">`)
			}
			w.write(`<c r="` + xlsxAddress(cell.Row, cell.Col) + `"` + xlsxValueXML(cell.Value) + "</c>")
			if w.err != nil {
				return nil, w.err
			}
		}
		if row != -1 {
			w.write("</row>")
		}
		w.write("</sheetData></worksheet>")
	}
	if w.err != nil {
		return nil, w.err
	}
	if err := w.zip.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxXLSXBytes {
		return nil, ErrInputTooLarge
	}
	return buf.Bytes(), nil
}

type xlsxWriter struct {
	zip       *zip.Writer
	file      io.Writer
	remaining int
	err       error
}

func (w *xlsxWriter) part(name, start string) {
	if w.err == nil {
		w.file, w.err = w.zip.Create(name)
		w.write(start)
	}
}

func (w *xlsxWriter) write(s string) {
	if w.err != nil {
		return
	}
	if len(s) > w.remaining {
		w.err = ErrInputTooLarge
		return
	}
	w.remaining -= len(s)
	_, w.err = io.WriteString(w.file, s)
}

func xlsxValueWorkbook(e *workbook.Envelope) (*workbook.Envelope, error) {
	if e == nil || e.Content == nil {
		return nil, errors.New("XLSX export requires a workbook")
	}
	if len(e.Content.Sheets) > maxXLSXSheets {
		return nil, ErrInputTooLarge
	}
	out := &workbook.Envelope{Schema: e.Schema, SchemaVersion: e.SchemaVersion, Content: &workbook.Workbook{}}
	budget := xlsxBudget{}
	for _, sheet := range e.Content.Sheets {
		if sheet == nil {
			return nil, errors.New("XLSX export requires a valid sheet")
		}
		if err := xlsxCheckTitle(sheet.Name); err != nil {
			return nil, err
		}
		name := canonical.NormalizeString(sheet.Name)
		if err := xlsxCheckTitle(name); err != nil {
			return nil, err
		}
		if err := budget.addCells(len(sheet.Cells)); err != nil {
			return nil, err
		}
		projected := workbook.NewSheet(sheet.ID, name)
		seen := make(map[int64]struct{}, len(sheet.Cells))
		for _, cell := range sheet.Cells {
			if cell == nil || !workbook.ValidValue(cell.Value) {
				return nil, errors.New("XLSX export requires scalar cell values")
			}
			if cell.Row < 0 || cell.Row >= maxXLSXRows || cell.Col < 0 || cell.Col >= maxXLSXCols {
				return nil, fmt.Errorf("XLSX cell address (%d, %d) is out of range", cell.Row, cell.Col)
			}
			if err := xlsxMarkCell(seen, cell.Row, cell.Col); err != nil {
				return nil, err
			}
			value := cell.Value
			if s, ok := value.(string); ok {
				if err := xlsxCheckText(s); err != nil {
					return nil, err
				}
				s = canonical.NormalizeString(s)
				if err := budget.addText(s); err != nil {
					return nil, err
				}
				value = s
			}
			projected.Cells = append(projected.Cells, &workbook.Cell{Row: cell.Row, Col: cell.Col, Value: value})
		}
		out.Content.Sheets = append(out.Content.Sheets, projected)
	}
	workbook.Normalize(out)
	if err := workbook.Validate(out); err != nil {
		return nil, err
	}
	if err := xlsxUniqueTitles(out); err != nil {
		return nil, err
	}
	return out, nil
}

func xlsxValueXML(v any) string {
	switch value := v.(type) {
	case string:
		return ` t="inlineStr"><is><t xml:space="preserve">` + xmlEscape(xlsxEncodeText(value)) + "</t></is>"
	case bool:
		if value {
			return ` t="b"><v>1</v>`
		}
		return ` t="b"><v>0</v>`
	case int:
		return "><v>" + strconv.Itoa(value) + "</v>"
	case int64:
		return "><v>" + strconv.FormatInt(value, 10) + "</v>"
	case json.Number:
		f, _ := value.Float64()
		return "><v>" + strconv.FormatFloat(f, 'g', -1, 64) + "</v>"
	case float64:
		return "><v>" + strconv.FormatFloat(value, 'g', -1, 64) + "</v>"
	}
	return ">"
}

// ImportXLSX reads typed scalar values in worksheet tab order. Formula
// expressions and package parts outside the values subset are ignored.
func ImportXLSX(data []byte) (*workbook.Envelope, error) {
	// DOCX and XLSX share the same ZIP package bounds and part resolution.
	pkg, err := openDOCX(data)
	if err != nil {
		return nil, fmt.Errorf("open XLSX package: %w", err)
	}
	var rootRels xlsxRelationships
	if err := xlsxReadPart(pkg, "_rels/.rels", &rootRels); err != nil {
		return nil, err
	}
	if rootRels.main == nil {
		return nil, errors.New("missing XLSX workbook relationship")
	}
	mainPart := xlsxRelatedPart("", *rootRels.main, "officeDocument")
	var tabs xlsxWorkbook
	if err := xlsxReadPart(pkg, mainPart, &tabs); err != nil {
		return nil, err
	}
	var rels xlsxRelationships
	relPart := path.Join(path.Dir(mainPart), "_rels", path.Base(mainPart)+".rels")
	if err := xlsxReadPart(pkg, relPart, &rels); err != nil {
		return nil, err
	}
	var shared xlsxSharedStrings
	if rels.shared != nil {
		sharedPart := xlsxRelatedPart(mainPart, *rels.shared, "sharedStrings")
		if err := xlsxReadPart(pkg, sharedPart, &shared); err != nil {
			return nil, err
		}
	}

	e := workbook.NewEnvelope()
	e.Content.Sheets = nil
	budget := xlsxBudget{}
	parts := make(map[string]bool, len(tabs))
	for _, tab := range tabs {
		rel := rels.byID[tab.relationship]
		part := xlsxRelatedPart(mainPart, rel, "worksheet")
		if part == "" || parts[part] {
			return nil, fmt.Errorf("missing or repeated XLSX worksheet for tab %q", tab.name)
		}
		parts[part] = true
		sheet := workbook.NewSheet("s"+strconv.Itoa(len(e.Content.Sheets)+1), tab.name)
		worksheet := xlsxWorksheet{sheet: sheet, shared: shared, budget: &budget}
		if err := xlsxReadPart(pkg, part, &worksheet); err != nil {
			return nil, err
		}
		e.Content.Sheets = append(e.Content.Sheets, sheet)
	}
	workbook.Normalize(e)
	if err := workbook.Validate(e); err != nil {
		return nil, err
	}
	if err := xlsxUniqueTitles(e); err != nil {
		return nil, err
	}
	return e, nil
}

func xlsxReadPart(pkg *docxPackage, name string, dst any) error {
	if name != "" {
		present, err := pkg.readXML(name, dst)
		if err != nil {
			return fmt.Errorf("read XLSX part %q: %w", name, err)
		}
		if present {
			return nil
		}
	}
	return fmt.Errorf("missing XLSX part %q", name)
}

type xlsxTab struct {
	name, relationship string
}

type xlsxWorkbook []xlsxTab

func (w *xlsxWorkbook) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if !xlsxElement(start, "workbook") {
		return errors.New("expected a SpreadsheetML workbook")
	}
	ids := map[uint64]bool{}
	hasSheets := false
	return xlsxChildren(d, func(child xml.StartElement) error {
		if !xlsxElement(child, "sheets") {
			return d.Skip()
		}
		if hasSheets {
			return errors.New("repeated XLSX sheet list")
		}
		hasSheets = true
		return xlsxChildren(d, func(sheet xml.StartElement) error {
			if !xlsxElement(sheet, "sheet") {
				return d.Skip()
			}
			if len(*w) >= maxXLSXSheets {
				return ErrInputTooLarge
			}
			id, err := strconv.ParseUint(xlsxAttribute(sheet, "sheetId"), 10, 32)
			if err != nil || id == 0 || ids[id] {
				return errors.New("invalid XLSX sheet ID")
			}
			ids[id] = true
			name := xlsxAttribute(sheet, "name")
			if len(name) > 31*7 {
				return errors.New("invalid XLSX worksheet name")
			}
			tab := xlsxTab{name: canonical.NormalizeString(xlsxDecodeText(name))}
			for _, attr := range sheet.Attr {
				if attr.Name.Local == "id" && (attr.Name.Space == xlsxRelAttrNS || attr.Name.Space == xlsxStrictAttr) {
					tab.relationship = attr.Value
				}
			}
			if err := xlsxCheckTitle(tab.name); err != nil {
				return err
			}
			*w = append(*w, tab)
			return d.Skip()
		})
	})
}

type xlsxRelationship struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
	Mode   string `xml:"TargetMode,attr"`
}

type xlsxRelationships struct {
	byID   map[string]xlsxRelationship
	main   *xlsxRelationship
	shared *xlsxRelationship
}

func (r *xlsxRelationships) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if start.Name.Space != docxPkgRelNS || start.Name.Local != "Relationships" {
		return errors.New("expected XLSX package relationships")
	}
	r.byID = map[string]xlsxRelationship{}
	return xlsxChildren(d, func(child xml.StartElement) error {
		if child.Name.Space != docxPkgRelNS || child.Name.Local != "Relationship" {
			return d.Skip()
		}
		var rel xlsxRelationship
		if err := d.DecodeElement(&rel, &child); err != nil {
			return err
		}
		switch rel.Type {
		case docxRelNamespace + "officeDocument", docxStrictRelNS + "officeDocument":
			if r.main != nil {
				return errors.New("repeated XLSX workbook relationship")
			}
			r.main = &rel
		case docxRelNamespace + "sharedStrings", docxStrictRelNS + "sharedStrings":
			if r.shared != nil {
				return errors.New("repeated XLSX shared string relationship")
			}
			r.shared = &rel
		case docxRelNamespace + "worksheet", docxStrictRelNS + "worksheet":
			if len(r.byID) >= maxXLSXSheets {
				return ErrInputTooLarge
			}
			if _, ok := r.byID[rel.ID]; ok || rel.ID == "" {
				return errors.New("invalid XLSX worksheet relationship ID")
			}
			r.byID[rel.ID] = rel
		}
		return nil
	})
}

func xlsxRelatedPart(source string, rel xlsxRelationship, kind string) string {
	// Other relationship types and external targets never select a part.
	if rel.Mode != "" && rel.Mode != "Internal" {
		return ""
	}
	rels := docxRelationships{Items: []docxRelationship{{Type: rel.Type, Target: rel.Target, Mode: rel.Mode}}}
	return rels.part(source, kind)
}

type xlsxBudget struct {
	cells, textBytes int
}

func (b *xlsxBudget) addCells(count int) error {
	if count > maxXLSXCells-b.cells {
		return ErrInputTooLarge
	}
	b.cells += count
	return nil
}

func (b *xlsxBudget) addText(s string) error {
	if len(s) > maxDOCXXMLBytes-b.textBytes {
		return ErrInputTooLarge
	}
	if err := xlsxCheckText(s); err != nil {
		return err
	}
	b.textBytes += len(s)
	return nil
}

func xlsxCheckText(s string) error {
	if !xlsxTextLength(s, maxXLSXText) {
		return ErrInputTooLarge
	}
	if !utf8.ValidString(s) {
		return errors.New("XLSX text must be valid UTF-8")
	}
	return nil
}

type xlsxWorksheet struct {
	sheet  *workbook.Sheet
	shared xlsxSharedStrings
	budget *xlsxBudget
}

func (w *xlsxWorksheet) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if !xlsxElement(start, "worksheet") {
		return errors.New("expected a SpreadsheetML worksheet")
	}
	lastRow := -1
	var hasData bool
	seen := map[int64]struct{}{}
	err := xlsxChildren(d, func(child xml.StartElement) error {
		if !xlsxElement(child, "sheetData") {
			return d.Skip()
		}
		if hasData {
			return errors.New("repeated XLSX sheet data")
		}
		hasData = true
		return xlsxChildren(d, func(row xml.StartElement) error {
			if !xlsxElement(row, "row") {
				return d.Skip()
			}
			next := lastRow + 1
			explicit := xlsxAttribute(row, "r")
			if explicit != "" {
				var err error
				next, err = xlsxRow(explicit)
				if err != nil {
					return err
				}
			}
			var err error
			lastRow, err = w.readRow(d, seen, next, explicit != "")
			return err
		})
	})
	if err == nil && !hasData {
		return errors.New("missing XLSX sheet data")
	}
	return err
}

func (w *xlsxWorksheet) readRow(d *xml.Decoder, seen map[int64]struct{}, row int, fixedRow bool) (int, error) {
	col := -1
	err := xlsxChildren(d, func(child xml.StartElement) error {
		if !xlsxElement(child, "c") {
			return d.Skip()
		}
		if err := w.budget.addCells(1); err != nil {
			return err
		}
		next := col + 1
		if addr := xlsxAttribute(child, "r"); addr != "" {
			cellRow, cellCol, err := xlsxParseAddress(addr)
			if err != nil {
				return err
			}
			if !fixedRow && col == -1 {
				row = cellRow
			}
			if cellRow != row {
				return fmt.Errorf("XLSX cell %q is in the wrong row", addr)
			}
			next = cellCol
		}
		col = next
		if row >= maxXLSXRows || col >= maxXLSXCols {
			return errors.New("XLSX cell is out of range")
		}
		if err := xlsxMarkCell(seen, row, col); err != nil {
			return err
		}
		var cell xlsxCell
		if err := d.DecodeElement(&cell, &child); err != nil {
			return err
		}
		value, err := cell.scalar(w.shared)
		if err != nil {
			return fmt.Errorf("XLSX cell %s: %w", xlsxAddress(row, col), err)
		}
		if s, ok := value.(string); ok {
			s = canonical.NormalizeString(s)
			if err := w.budget.addText(s); err != nil {
				return err
			}
			value = s
		}
		if value != nil && value != "" {
			w.sheet.Cells = append(w.sheet.Cells, &workbook.Cell{Row: row, Col: col, Value: value})
		}
		return nil
	})
	if err == nil && row >= maxXLSXRows {
		err = errors.New("XLSX row is out of range")
	}
	return row, err
}

type xlsxCell struct {
	Type    string      `xml:"t,attr"`
	Value   *string     `xml:"v"`
	Inline  *xlsxString `xml:"is"`
	Formula *struct{}   `xml:"f"`
}

func (c xlsxCell) scalar(shared xlsxSharedStrings) (any, error) {
	if c.Type == "inlineStr" {
		if c.Inline != nil && c.Formula == nil {
			return string(*c.Inline), nil
		}
		return nil, nil
	}
	if c.Value == nil || *c.Value == "" {
		return nil, nil
	}
	if len(*c.Value) > maxXLSXText*7 {
		return nil, ErrInputTooLarge
	}
	raw := strings.TrimSpace(*c.Value)
	switch c.Type {
	case "", "n":
		if !strings.ContainsAny(raw, "_xXpP") {
			if f, err := strconv.ParseFloat(raw, 64); err == nil && workbook.ValidValue(f) {
				return f, nil
			}
		}
	case "b":
		switch raw {
		case "0", "false":
			return false, nil
		case "1", "true":
			return true, nil
		}
	case "s":
		if i, err := strconv.Atoi(raw); err == nil && i >= 0 && i < len(shared) {
			return shared[i], nil
		}
	case "str", "d", "e":
		return xlsxDecodeText(*c.Value), nil
	}
	return nil, fmt.Errorf("invalid value for cell type %q", c.Type)
}

type xlsxSharedStrings []string

func (s *xlsxSharedStrings) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if !xlsxElement(start, "sst") {
		return errors.New("expected SpreadsheetML shared strings")
	}
	budget := xlsxBudget{}
	return xlsxChildren(d, func(child xml.StartElement) error {
		if !xlsxElement(child, "si") {
			return d.Skip()
		}
		if err := budget.addCells(1); err != nil {
			return err
		}
		var value xlsxString
		if err := d.DecodeElement(&value, &child); err != nil {
			return err
		}
		normalized := canonical.NormalizeString(string(value))
		if err := budget.addText(normalized); err != nil {
			return err
		}
		*s = append(*s, normalized)
		return nil
	})
}

type xlsxString string

func (s *xlsxString) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var out strings.Builder
	appendText := func(t xml.StartElement) error {
		if !xlsxElement(t, "t") {
			return d.Skip()
		}
		var text string
		if err := d.DecodeElement(&text, &t); err != nil {
			return err
		}
		if len(text) > maxXLSXText*7 {
			return ErrInputTooLarge
		}
		text = xlsxDecodeText(text)
		if len(text) > maxXLSXText*4-out.Len() {
			return ErrInputTooLarge
		}
		out.WriteString(text)
		return nil
	}
	err := xlsxChildren(d, func(child xml.StartElement) error {
		if xlsxElement(child, "r") {
			return xlsxChildren(d, appendText)
		}
		return appendText(child)
	})
	if err != nil {
		return err
	}
	*s = xlsxString(out.String())
	return nil
}

func xlsxChildren(d *xml.Decoder, visit func(xml.StartElement) error) error {
	for {
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch elem := t.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if err := visit(elem); err != nil {
				return err
			}
		}
	}
}

func xlsxElement(start xml.StartElement, local string) bool {
	return start.Name.Local == local && (start.Name.Space == xlsxNS || start.Name.Space == xlsxStrictNS)
}

func xlsxAttribute(start xml.StartElement, name string) string {
	for _, attr := range start.Attr {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func xlsxAddress(row, col int) string {
	var letters [3]byte
	n := len(letters)
	for col++; col > 0; col = (col - 1) / 26 {
		n--
		letters[n] = byte('A' + (col-1)%26)
	}
	return string(letters[n:]) + strconv.Itoa(row+1)
}

func xlsxParseAddress(s string) (row, col int, err error) {
	i := 0
	for ; i < len(s) && i < 3; i++ {
		ch := s[i]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		if ch < 'A' || ch > 'Z' {
			break
		}
		col = col*26 + int(ch-'A'+1)
	}
	if col < 1 || col > maxXLSXCols {
		return 0, 0, fmt.Errorf("invalid XLSX cell address %q", s)
	}
	row, err = xlsxRow(s[i:])
	return row, col - 1, err
}

func xlsxRow(s string) (int, error) {
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil || n < 1 || n > maxXLSXRows {
		return 0, fmt.Errorf("invalid XLSX row number %q", s)
	}
	return int(n - 1), nil
}

func xlsxMarkCell(seen map[int64]struct{}, row, col int) error {
	address := int64(row)*maxXLSXCols + int64(col)
	if _, exists := seen[address]; exists {
		return fmt.Errorf("duplicate XLSX cell %s", xlsxAddress(row, col))
	}
	seen[address] = struct{}{}
	return nil
}

func xlsxCheckTitle(title string) error {
	if title == "" || !xlsxTextLength(title, 31) || !utf8.ValidString(title) ||
		strings.ContainsAny(title, "[]:*?/\\") || strings.HasPrefix(title, "'") || strings.HasSuffix(title, "'") ||
		strings.IndexFunc(title, func(r rune) bool { return r < ' ' || r == 0xfffe || r == 0xffff }) >= 0 {
		return errors.New("invalid XLSX worksheet name")
	}
	return nil
}

func xlsxUniqueTitles(e *workbook.Envelope) error {
	var names []string
	for _, sheet := range e.Content.Sheets {
		for _, name := range names {
			if strings.EqualFold(name, sheet.Name) {
				return errors.New("duplicate XLSX worksheet name")
			}
		}
		names = append(names, sheet.Name)
	}
	return nil
}

func xlsxTextLength(s string, limit int) bool {
	for _, r := range s {
		limit--
		if r > 0xffff {
			limit--
		}
		if limit < 0 {
			return false
		}
	}
	return true
}

func xlsxEscapeUnit(s string) (uint16, bool) {
	if len(s) < 7 || s[0] != '_' || s[1] != 'x' || s[6] != '_' {
		return 0, false
	}
	unit, err := strconv.ParseUint(s[2:6], 16, 16)
	return uint16(unit), err == nil
}

func xlsxEncodeText(s string) string {
	var out strings.Builder
	for i, r := range s {
		_, escaped := xlsxEscapeUnit(s[i:])
		switch {
		case escaped:
			out.WriteString("_x005F_")
		case r < ' ' && r != '\t' && r != '\n', r == 0xfffe, r == 0xffff:
			fmt.Fprintf(&out, "_x%04X_", r)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

func xlsxDecodeText(s string) string {
	first := strings.Index(s, "_x")
	if first < 0 {
		return s
	}
	var out strings.Builder
	out.WriteString(s[:first])
	for i := first; i < len(s); {
		unit, ok := xlsxEscapeUnit(s[i:])
		if !ok {
			out.WriteByte(s[i])
			i++
			continue
		}
		i += 7
		r := rune(unit)
		if utf16.IsSurrogate(r) {
			if next, ok := xlsxEscapeUnit(s[i:]); ok && utf16.DecodeRune(r, rune(next)) != utf8.RuneError {
				r = utf16.DecodeRune(r, rune(next))
				i += 7
			}
		}
		out.WriteRune(r)
	}
	return out.String()
}
