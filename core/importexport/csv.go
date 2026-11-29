package importexport

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/workbook"
)

const (
	MaxCSVBytes     = 4 << 20
	maxCSVGridCells = 1_000_000
)

// ImportCSV reads a UTF-8 CSV as a single sheet of literal strings.
func ImportCSV(data []byte) (*workbook.Envelope, error) {
	if len(data) > MaxCSVBytes {
		return nil, ErrInputTooLarge
	}
	if !utf8.Valid(data) {
		return nil, errors.New("CSV must use UTF-8")
	}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	env := workbook.NewEnvelope()
	sheet := env.Content.Sheets[0]
	var columns int
	for row, offset := 0, int64(0); ; row++ {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		// encoding/csv skips blank lines ahead of each record. Count those
		// lines separately without counting line breaks inside quoted fields.
		end := r.InputOffset()
		for skipped := data[offset:end]; len(skipped) > 0; row++ {
			if skipped[0] == '\n' {
				skipped = skipped[1:]
			} else if len(skipped) >= 2 && skipped[0] == '\r' && skipped[1] == '\n' {
				skipped = skipped[2:]
			} else {
				break
			}
		}
		offset = end
		columns = max(columns, len(record))
		if row >= maxCSVGridCells/columns {
			return nil, ErrInputTooLarge
		}
		for col, value := range record {
			if value != "" {
				sheet.Cells = append(sheet.Cells, &workbook.Cell{Row: row, Col: col, Value: value})
			}
		}
	}
	workbook.Normalize(env)
	return env, workbook.Validate(env)
}

// ExportCSV writes a selected sheet's scalar values. An empty sheet ID selects
// the first tab. Formula-like strings are made inert for spreadsheet readers.
func ExportCSV(env *workbook.Envelope, sheetID string) ([]byte, error) {
	if err := workbook.Validate(env); err != nil {
		return nil, err
	}
	sheet := env.Content.Sheets[0]
	if sheetID != "" {
		sheet = env.FindSheet(sheetID)
		if sheet == nil {
			return nil, &workbook.Error{Code: workbook.CodeNodeNotFound, Message: "CSV sheet does not exist"}
		}
	}
	var maxRow, maxCol int
	for _, cell := range sheet.Cells {
		maxRow = max(maxRow, cell.Row)
		maxCol = max(maxCol, cell.Col)
	}
	if maxCol >= maxCSVGridCells || maxRow >= maxCSVGridCells/(maxCol+1) {
		return nil, ErrInputTooLarge
	}
	if len(sheet.Cells) == 0 {
		return []byte{}, nil
	}

	var out csvBuffer
	w := csv.NewWriter(&out)
	rows := make(map[int][]*workbook.Cell)
	for _, cell := range sheet.Cells {
		rows[cell.Row] = append(rows[cell.Row], cell)
	}
	record := make([]string, maxCol+1)
	for row := 0; row <= maxRow; row++ {
		clear(record)
		for _, cell := range rows[row] {
			switch value := cell.Value.(type) {
			case nil:
			case string:
				record[cell.Col] = safeCSVText(value)
			default:
				record[cell.Col] = fmt.Sprint(value)
			}
		}
		if len(record) == 1 && record[0] == "" {
			// A physical blank line would be skipped by CSV readers.
			w.Flush()
			if err := w.Error(); err != nil {
				return nil, err
			}
			if _, err := out.Write([]byte("\"\"\n")); err != nil {
				return nil, err
			}
		} else if err := w.Write(record); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	data := out.data.Bytes()
	if bytes.HasPrefix(data, []byte("\ufeff")) {
		// The writer left A1 unquoted. Quote it so its leading U+FEFF
		// cannot be confused with a file-level UTF-8 signature on import.
		if len(data) > MaxCSVBytes-2 {
			return nil, ErrInputTooLarge
		}
		end := bytes.IndexAny(data, ",\n")
		data = bytes.Join([][]byte{{'"'}, data[:end], {'"'}, data[end:]}, nil)
	}
	return data, nil
}

func safeCSVText(value string) string {
	first, _ := utf8.DecodeRuneInString(value)
	trimmed := strings.TrimLeftFunc(value, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
	operator, _ := utf8.DecodeRuneInString(trimmed)
	if strings.ContainsRune("\t\r\n", first) || strings.ContainsRune("=+-@＝＋－＠", operator) {
		return "'" + value
	}
	return value
}

type csvBuffer struct{ data bytes.Buffer }

func (b *csvBuffer) Write(data []byte) (int, error) {
	if len(data) > MaxCSVBytes-b.data.Len() {
		return 0, ErrInputTooLarge
	}
	return b.data.Write(data)
}
