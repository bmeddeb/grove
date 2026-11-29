package importexport

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/workbook"
)

func TestXLSXRoundTripValues(t *testing.T) {
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Name = "Budget & Costs"
	e.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 3, Col: 31, Value: 13.25, Formula: "=A1"},
		{Row: 0, Col: 2, Value: " =SUM(A1)\t\n🌱 & <x>\r_x0041_ "},
		{Row: 0, Col: 0, Value: 0},
		{Row: 3, Col: 32, Value: false, Formula: "=A1"},
		{Row: 3, Col: 33, Value: "cached", Formula: "=A1"},
		{Row: 4, Col: 0, Formula: "=A1"},
		{Row: maxXLSXRows - 1, Col: maxXLSXCols - 1, Value: true},
	}
	e.Content.Sheets = append(e.Content.Sheets, workbook.NewSheet("opaque", "Plan"))
	original := e.Clone()

	data, err := ExportXLSX(e)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ExportXLSX(e)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatalf("XLSX export is not deterministic: %v", err)
	}
	if !reflect.DeepEqual(e, original) {
		t.Fatalf("XLSX export mutated workbook: %#v", e.Content)
	}
	got, err := ImportXLSX(data)
	if err != nil {
		t.Fatal(err)
	}
	want := workbook.NewEnvelope()
	want.Content.Sheets[0].Name = "Budget & Costs"
	want.Content.Sheets[0].Cells = []*workbook.Cell{
		{Row: 0, Col: 0, Value: float64(0)},
		{Row: 0, Col: 2, Value: " =SUM(A1)\t\n🌱 & <x>\r_x0041_ "},
		{Row: 3, Col: 31, Value: 13.25},
		{Row: 3, Col: 32, Value: false},
		{Row: 3, Col: 33, Value: "cached"},
		{Row: maxXLSXRows - 1, Col: maxXLSXCols - 1, Value: true},
	}
	want.Content.Sheets = append(want.Content.Sheets, workbook.NewSheet("s2", "Plan"))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("XLSX round trip returned sheets %#v and %#v", got.Content.Sheets[0], got.Content.Sheets[1])
	}
	pkg, err := openDOCX(data)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := pkg.files["xl/worksheets/sheet1.xml"].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	var xml bytes.Buffer
	if _, err := xml.ReadFrom(entry); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(xml.String(), "<f") || !strings.Contains(xml.String(), `t="inlineStr"`) {
		t.Fatalf("expected values-only worksheet XML: %s", &xml)
	}
}

const testForeignSheet = `<row r="3">
	<c r="A3" t="s"><v>1</v></c>
	<c r="D3" t="str"><f>CONCAT("x","y")</f><v> xy </v></c>
	<c r="E3"><f>1+2</f><v>3</v></c>
	<c r="F3"><f>1+2</f><v/></c>
	<c r="G3" t="e"><f>1/0</f><v>#DIV/0!</v></c>
</row>
<row><c r="C10" t="inlineStr"><is><r><t>left</t></r><r><t> right</t></r></is></c><c t="b"><v>1</v></c></row>`

func testForeignXLSX(t *testing.T, target, rows string) []byte {
	t.Helper()
	return testDOCXArchive(t,
		[2]string{"_rels/.rels", `<Relationships xmlns="` + docxPkgRelNS + `"><Relationship Id="r1" Type="` + docxStrictRelNS + `officeDocument" Target="custom/books/main.xml"/></Relationships>`},
		[2]string{"custom/books/main.xml", `<workbook xmlns="` + xlsxStrictNS + `" xmlns:rel="` + xlsxStrictAttr + `"><sheets><sheet name="First" sheetId="9" rel:id="r9"/><sheet name="Second" sheetId="2" rel:id="r2"/></sheets></workbook>`},
		[2]string{"custom/books/_rels/main.xml.rels", `<Relationships xmlns="` + docxPkgRelNS + `">
			<Relationship Id="r1" Type="` + docxStrictRelNS + `sharedStrings" Target="/other/strings.xml"/>
			<Relationship Id="r2" Type="` + docxStrictRelNS + `worksheet" Target="second.xml"/>
			<Relationship Id="r9" Type="` + docxStrictRelNS + `worksheet" ` + target + `/>
			<Relationship Id="r99" Type="` + docxStrictRelNS + `externalLink" Target="https://example.com/workbook.xlsx" TargetMode="External"/>
		</Relationships>`},
		[2]string{"custom/data/first.xml", `<worksheet xmlns="` + xlsxStrictNS + `"><dimension ref="A1:XFD1048576"/><sheetData>` + rows + `</sheetData></worksheet>`},
		[2]string{"custom/books/second.xml", `<worksheet xmlns="` + xlsxStrictNS + `"><sheetData><row><c><v>-1.25e2</v></c></row></sheetData></worksheet>`},
		[2]string{"other/strings.xml", `<sst xmlns="` + xlsxStrictNS + `"><si><t>unused</t></si><si><r><rPr><b/></rPr><t xml:space="preserve"> lead</t></r><rPh sb="0" eb="2"><t>annotation</t></rPh><r><t>_x000D__xD83C__xDF31_</t></r></si></sst>`},
	)
}

func TestXLSXRelationshipAndStringImport(t *testing.T) {
	e, err := ImportXLSX(testForeignXLSX(t, `Target="../data/first.xml"`, testForeignSheet))
	if err != nil {
		t.Fatal(err)
	}
	wantFirst := &workbook.Sheet{ID: "s1", Name: "First", Cells: []*workbook.Cell{
		{Row: 2, Col: 0, Value: " lead\r🌱"},
		{Row: 2, Col: 3, Value: " xy "},
		{Row: 2, Col: 4, Value: float64(3)},
		{Row: 2, Col: 6, Value: "#DIV/0!"},
		{Row: 9, Col: 2, Value: "left right"},
		{Row: 9, Col: 3, Value: true},
	}}
	wantSecond := &workbook.Sheet{ID: "s2", Name: "Second", Cells: []*workbook.Cell{{Value: float64(-125)}}}
	if !reflect.DeepEqual(e.Content.Sheets, []*workbook.Sheet{wantFirst, wantSecond}) {
		t.Fatalf("unexpected imported sheets: %#v and %#v", e.Content.Sheets[0], e.Content.Sheets[1])
	}
}

func TestXLSXRejectsMalformedData(t *testing.T) {
	cases := []struct {
		name, target, rows string
	}{
		{"external", `Target="https://example.com/data.xml" TargetMode="External"`, ""},
		{"missing worksheet", `Target="missing.xml"`, ""},
		{"invalid coordinate", `Target="../data/first.xml"`, `<row><c r="XFE1"><v>1</v></c></row>`},
		{"wrong row", `Target="../data/first.xml"`, `<row r="2"><c r="A1"><v>1</v></c></row>`},
		{"duplicate cell", `Target="../data/first.xml"`, `<row><c r="A1"/><c r="A1"><v>1</v></c></row>`},
		{"shared string index", `Target="../data/first.xml"`, `<row><c t="s"><v>4</v></c></row>`},
		{"nonfinite number", `Target="../data/first.xml"`, `<row><c><v>1e999</v></c></row>`},
		{"broken XML", `Target="../data/first.xml"`, `<row><c><v>1</c></row>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ImportXLSX(testForeignXLSX(t, tc.target, tc.rows)); err == nil {
				t.Fatal("malformed XLSX accepted")
			}
		})
	}
	if _, err := ImportXLSX([]byte("not a ZIP")); err == nil {
		t.Fatal("invalid archive accepted")
	}
}

func TestXLSXBounds(t *testing.T) {
	if _, err := ImportXLSX(make([]byte, MaxXLSXBytes+1)); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized archive returned %v", err)
	}
	tooLong := strings.Repeat("🌱", maxXLSXText/2+1)
	e := workbook.NewEnvelope()
	e.Content.Sheets[0].Cells = []*workbook.Cell{{Value: tooLong}}
	if _, err := ExportXLSX(e); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized cell export returned %v", err)
	}
	rows := `<row><c t="inlineStr"><is><t>` + tooLong + `</t></is></c></row>`
	if _, err := ImportXLSX(testForeignXLSX(t, `Target="../data/first.xml"`, rows)); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized cell import returned %v", err)
	}
	budget := xlsxBudget{cells: maxXLSXCells - 1, textBytes: maxDOCXXMLBytes - 1}
	if err := budget.addCells(1); err != nil {
		t.Fatalf("cell at limit returned %v", err)
	}
	if err := budget.addCells(1); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized cell count returned %v", err)
	}
	if err := budget.addText("界"); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized string total returned %v", err)
	}
	first, second := "<first/>", "<second/>"
	pkg, err := openDOCX(testDOCXArchive(t, [2]string{"first.xml", first}, [2]string{"second.xml", second}))
	if err != nil {
		t.Fatal(err)
	}
	pkg.remaining = int64(len(first) + len(second) - 1)
	var part struct{}
	if err := xlsxReadPart(pkg, "first.xml", &part); err != nil {
		t.Fatalf("first part at aggregate limit returned %v", err)
	}
	if err := xlsxReadPart(pkg, "second.xml", &part); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversized aggregate XML returned %v", err)
	}
}
