package document

import (
	"errors"
	"testing"
)

func TestSetPageSetup(t *testing.T) {
	base := NewEnvelope()
	setup := DefaultPageSetup()
	const header = "Cafe\u0301\r\nTitle\rLine\tNotes\x00\x08\v\f\x0e\x1f"
	setup.Header = header
	setup.Footer = "Footer\xff\uFFFE\uFFFF🌱"
	configured, err := Apply(base, Command{Type: CmdSetPageSetup, PageSetup: &setup})
	if err != nil {
		t.Fatal(err)
	}
	if configured.SchemaVersion != PageSetupSchemaVersion || configured.PageSetup == nil ||
		configured.PageSetup.Header != "Cafe\u0301\nTitle\nLine\tNotes\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD" ||
		configured.PageSetup.Footer != "Footer\uFFFD\uFFFD\uFFFD🌱" {
		t.Fatalf("configured page = %+v, version %d", configured.PageSetup, configured.SchemaVersion)
	}
	if base.SchemaVersion != SchemaVersion || base.PageSetup != nil || setup.Header != header {
		t.Fatal("setting the page setup modified the input")
	}
	setup.WidthTwips++
	if configured.PageSetup.WidthTwips != 12240 {
		t.Fatal("configured page aliases the incoming command")
	}

	for _, cmd := range []Command{
		{Type: CmdInsertTable, NewID: "table", Rows: 2, Cols: 2},
		{Type: CmdInsertImage, NewID: "image", AssetID: "asset1"},
	} {
		next, err := Apply(configured, cmd)
		if err != nil {
			t.Fatalf("%s on v4: %v", cmd.Type, err)
		}
		if next.SchemaVersion != PageSetupSchemaVersion || next.PageSetup == nil || *next.PageSetup != *configured.PageSetup {
			t.Fatalf("%s changed the page setup: %+v", cmd.Type, next)
		}
		next.PageSetup.MarginTopTwips = 0
		if configured.PageSetup.MarginTopTwips != 1440 {
			t.Fatalf("%s shares the original page setup", cmd.Type)
		}
	}

	encoded, hash, err := EncodeSnapshot(configured)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeSnapshot(encoded)
	if err != nil {
		t.Fatal(err)
	}
	restoredHash, err := ContentHash(restored)
	if err != nil || restoredHash != hash || restored.PageSetup == nil || *restored.PageSetup != *configured.PageSetup {
		t.Fatalf("decoded page setup = %+v, hash %q, error %v", restored.PageSetup, restoredHash, err)
	}
	for _, current := range []*Envelope{base, configured} {
		reset, err := Apply(current, Command{Type: CmdSetPageSetup})
		if err != nil {
			t.Fatal(err)
		}
		if reset.SchemaVersion != current.SchemaVersion || reset.PageSetup != nil {
			t.Fatalf("reset page = %+v, version %d", reset.PageSetup, reset.SchemaVersion)
		}
	}
}

func TestPageSetupValidation(t *testing.T) {
	valid := DefaultPageSetup()
	legacy := NewEnvelope()
	legacy.PageSetup = &valid
	var schemaError *Error
	if err := Validate(legacy); !errors.As(err, &schemaError) || schemaError.Code != CodeInvalidSchema {
		t.Fatalf("legacy page setup error = %v, want %s", err, CodeInvalidSchema)
	}
	if err := ValidatePageSetup(nil); err != nil {
		t.Fatalf("default page setup error = %v", err)
	}

	for _, tt := range []struct {
		name string
		edit func(*PageSetup)
	}{
		{"too narrow", func(p *PageSetup) { p.WidthTwips = 1439 }},
		{"too long", func(p *PageSetup) { p.HeightTwips = 31681 }},
		{"negative margin", func(p *PageSetup) { p.MarginTopTwips = -1 }},
		{"no remaining width", func(p *PageSetup) { p.MarginLeftTwips = p.WidthTwips - p.MarginRightTwips }},
		{"no remaining height", func(p *PageSetup) { p.MarginBottomTwips = p.HeightTwips - p.MarginTopTwips }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setup := valid
			tt.edit(&setup)
			_, err := Apply(NewEnvelope(), Command{Type: CmdSetPageSetup, PageSetup: &setup})
			var invalid *Error
			if !errors.As(err, &invalid) || invalid.Code != CodeInvalidCommand {
				t.Fatalf("set page setup error = %v, want %s", err, CodeInvalidCommand)
			}
			if err := ValidatePageSetup(&setup); !errors.As(err, &invalid) || invalid.Code != CodeInvalidSchema {
				t.Fatalf("validate page setup error = %v, want %s", err, CodeInvalidSchema)
			}
		})
	}
}
