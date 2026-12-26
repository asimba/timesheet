package main
import (
	"archive/zip"
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
)
type cell struct {
	v        string
	style    int
	hasStyle bool
	numeric  *float64
}
type sheetData struct {
	month   string
	entries []WorkEntry
}
type dateGroup struct {
	start int
	end   int
}
type rowData struct {
	duration    int64
	groupName   string
	projectName string
	projectCode string
	empName     string
	employees   []string
	empSeen     map[string]bool
	empDuration map[string]int64
}
func colWidthFromMaxLen(maxLen int) float64 {
	if maxLen <= 0 {
		maxLen = 1
	}
	w := float64(maxLen)*1.2 + 2
	return math.Round(w*100) / 100
}
func columnLetter(n int) string {
	var out []byte
	for n > 0 {
		n--
		out = append([]byte{byte('A' + n%26)}, out...)
		n /= 26
	}
	return string(out)
}
func writeRow(b *strings.Builder, rowNum int, cells []cell, style int, writeEmpty bool) {
	fmt.Fprintf(b, `<row r="%d">`, rowNum)
	for i, c := range cells {
		col := columnLetter(i + 1)
		ref := fmt.Sprintf("%s%d", col, rowNum)
		st := style
		if c.hasStyle {
			st = c.style
		}
		if c.numeric != nil {
			fmt.Fprintf(b, `<c r="%s" s="%d"><v>%s</v></c>`,
				ref, st, strconv.FormatFloat(*c.numeric, 'f', -1, 64))
			continue
		}
		if c.v == "" {
			if !writeEmpty {
				continue
			}
			fmt.Fprintf(b, `<c r="%s" s="%d"/>`, ref, st)
			continue
		}
		fmt.Fprintf(b, `<c r="%s" t="inlineStr" s="%d"><is><t xml:space="preserve">%s</t></is></c>`,
			ref, st, xmlEscape(c.v))
	}
	b.WriteString(`</row>`)
}
func buildContentTypesXML(sheetCount int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`+
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`+
	`<Default Extension="xml" ContentType="application/xml"/>`+
	`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`+
	`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	for i := 1; i <= sheetCount; i++ {
		fmt.Fprintf(&b, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i)
	}
	b.WriteString(`</Types>`)
	return b.String()
}
func buildWorkbookXMLMulti(sheets []sheetData) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" `+
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	for i, sh := range sheets {
		name := monthLabel(sh.month)
		if name == "" {
			name = fmt.Sprintf("Лист%d", i+1)
		}
		r := []rune(name)
		if len(r) > 31 {
			name = string(r[:31])
		}
		fmt.Fprintf(&b, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`,
			xmlEscape(name), i+1, i+1)
	}
	b.WriteString(`</sheets></workbook>`)
	return b.String()
}
func buildWorkbookRelsXMLMulti(sheetCount int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 1; i <= sheetCount; i++ {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i, i)
	}
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, sheetCount+1)
	b.WriteString(`</Relationships>`)
	return b.String()
}
func buildEmployeesXLSX(employees []Employee) ([]byte, error) {
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)
	files := []struct {
		name string
		body []byte
	}{
		{"[Content_Types].xml", []byte(buildContentTypesXML(1))},
		{"_rels/.rels", []byte(rootRelsXML)},
		{"xl/workbook.xml", []byte(buildEmployeesWorkbookXML)},
		{"xl/_rels/workbook.xml.rels", []byte(buildWorkbookRelsXMLMulti(1))},
		{"xl/styles.xml", []byte(stylesXML)},
		{"xl/worksheets/sheet1.xml", []byte(buildEmployeesSheetXML(employees))},
	}
	for _, f := range files {
		fw, err := zw.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(f.body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func buildGroupsXLSX(groups []Group) ([]byte, error) {
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)
	files := []struct {
		name string
		body []byte
	}{
		{"[Content_Types].xml", []byte(buildContentTypesXML(1))},
		{"_rels/.rels", []byte(rootRelsXML)},
		{"xl/workbook.xml", []byte(buildGroupsWorkbookXML)},
		{"xl/_rels/workbook.xml.rels", []byte(buildWorkbookRelsXMLMulti(1))},
		{"xl/styles.xml", []byte(stylesXML)},
		{"xl/worksheets/sheet1.xml", []byte(buildGroupsSheetXML(groups))},
	}
	for _, f := range files {
		fw, err := zw.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(f.body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func buildProjectsXLSX(projects []Project) ([]byte, error) {
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)
	files := []struct {
		name string
		body []byte
	}{
		{"[Content_Types].xml", []byte(buildContentTypesXML(1))},
		{"_rels/.rels", []byte(rootRelsXML)},
		{"xl/workbook.xml", []byte(buildProjectsWorkbookXML)},
		{"xl/_rels/workbook.xml.rels", []byte(buildWorkbookRelsXMLMulti(1))},
		{"xl/styles.xml", []byte(stylesXML)},
		{"xl/worksheets/sheet1.xml", []byte(buildProjectsSheetXML(projects))},
	}
	for _, f := range files {
		fw, err := zw.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(f.body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func packageXLSX(
	sheets []sheetData,
	buildWorkbook func([]sheetData) string,
	buildSheet func(month string, entries []WorkEntry) string,
) ([]byte, error) {
	if len(sheets) == 0 {
		sheets = []sheetData{{month: "", entries: nil}}
	}
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)
	files := make([]struct {
		name string
		body []byte
	}, 0, 5+len(sheets))
	files = append(files,
		struct{ name string; body []byte }{"[Content_Types].xml", []byte(buildContentTypesXML(len(sheets)))},
		struct{ name string; body []byte }{"_rels/.rels", []byte(rootRelsXML)},
		struct{ name string; body []byte }{"xl/workbook.xml", []byte(buildWorkbook(sheets))},
		struct{ name string; body []byte }{"xl/_rels/workbook.xml.rels", []byte(buildWorkbookRelsXMLMulti(len(sheets)))},
		struct{ name string; body []byte }{"xl/styles.xml", []byte(stylesXML)},
	)
	for i, sh := range sheets {
		files = append(files, struct{ name string; body []byte }{
			fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1),
			[]byte(buildSheet(sh.month, sh.entries)),
		})
	}
	for _, f := range files {
		fw, err := zw.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(f.body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
func buildTimesheetXLSX(emp *Employee, worksMonth string, entries []WorkEntry, projectKeywords map[int64]string) ([]byte, error) {
	return buildTimesheetXLSXSheets(emp, []sheetData{
		{month: worksMonth, entries: entries},
	}, projectKeywords)
}
func buildTimesheetXLSXAll(emp *Employee, sheets []sheetData, projectKeywords map[int64]string) ([]byte, error) {
	return buildTimesheetXLSXSheets(emp, sheets, projectKeywords)
}
func buildTimesheetXLSXSheets(emp *Employee, sheets []sheetData, projectKeywords map[int64]string) ([]byte, error) {
	return packageXLSX(sheets,
		buildWorkbookXMLMulti,
		func(month string, entries []WorkEntry) string {
			return buildSheetXML(emp, month, entries, projectKeywords)
		},
	)
}
func buildGroupStatsXLSX(group *Group, sheets []sheetData) ([]byte, error) {
	return packageXLSX(sheets,
		buildWorkbookXMLMulti,
		func(month string, entries []WorkEntry) string {
			return buildGroupStatsSheetXML(group, month, entries)
		},
	)
}
func buildEmployeeStatsXLSX(groupName string, sheets []sheetData) ([]byte, error) {
	return packageXLSX(sheets,
		buildWorkbookXMLMulti,
		func(month string, entries []WorkEntry) string {
			return buildEmployeeStatsSheetXML(groupName, month, entries)
		},
	)
}
func buildProjectStatsXLSX(project *Project, sheets []sheetData) ([]byte, error) {
	return packageXLSX(sheets,
		buildWorkbookXMLMulti,
		func(month string, entries []WorkEntry) string {
			return buildProjectStatsSheetXML(project, month, entries)
		},
	)
}
func buildIndividualEmployeeStatsXLSX(groupName, empName string, sheets []sheetData) ([]byte, error) {
	return packageXLSX(sheets,
		buildWorkbookXMLMulti,
		func(month string, entries []WorkEntry) string {
			return buildIndividualEmployeeStatsSheetXML(groupName, empName, month, entries)
		},
	)
}
const headerXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`+
	`<cols>`
const rootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>`+
	`</Relationships>`
const buildEmployeesWorkbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`+
	`<sheets><sheet name="Сотрудники" sheetId="1" r:id="rId1"/></sheets></workbook>`
const buildGroupsWorkbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`+
	`<sheets><sheet name="Группы и отделы" sheetId="1" r:id="rId1"/></sheets></workbook>`
const buildProjectsWorkbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`+
	`<sheets><sheet name="Объекты и проекты" sheetId="1" r:id="rId1"/></sheets></workbook>`
const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
	`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`+
	`<numFmts count="2">`+
		`<numFmt numFmtId="165" formatCode="[hh]:mm"/>`+
		`<numFmt numFmtId="166" formatCode="0.00"/>`+
	`</numFmts>`+
	`<fonts count="2">`+
		`<font><sz val="11"/><name val="Calibri"/></font>`+
		`<font><b/><sz val="11"/><name val="Calibri"/></font>`+
	`</fonts>`+
	`<fills count="1">`+
		`<fill><patternFill patternType="none"/></fill>`+
	`</fills>`+
	`<borders count="2">`+
		`<border><left/><right/><top/><bottom/><diagonal/></border>`+
		`<border>`+
			`<left style="thin"><color rgb="FF000000"/></left>`+
			`<right style="thin"><color rgb="FF000000"/></right>`+
			`<top style="thin"><color rgb="FF000000"/></top>`+
			`<bottom style="thin"><color rgb="FF000000"/></bottom>`+
			`<diagonal/>`+
		`</border>`+
	`</borders>`+
	`<cellStyleXfs count="2">`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0"/>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" applyBorder="1"/>`+
	`</cellStyleXfs>`+
	`<cellXfs count="17">`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="1" xfId="1" applyFont="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment horizontal="right" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment horizontal="left" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment horizontal="left" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" wrapText="1"/></xf>`+
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="1" xfId="1" applyFont="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center" wrapText="1"/></xf>`+
		`<xf numFmtId="165" fontId="0" fillId="0" borderId="1" xfId="1" applyNumberFormat="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment horizontal="left" vertical="center"/></xf>`+
		`<xf numFmtId="166" fontId="0" fillId="0" borderId="1" xfId="1" applyNumberFormat="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1" applyAlignment="1"><alignment horizontal="left" vertical="center"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="1" applyBorder="1" applyAlignment="1"><alignment horizontal="left" vertical="center" wrapText="1"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment horizontal="right" vertical="center" wrapText="1"/></xf>`+
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" applyAlignment="1"><alignment horizontal="left" vertical="center" wrapText="1"/></xf>`+
	`</cellXfs>`+
	`</styleSheet>`