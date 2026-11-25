package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type csvTestFile struct {
	bytes.Buffer
	writeErr   error
	closeErr   error
	writes     int
	closes     int
	writeBytes int
}

func (f *csvTestFile) Write(p []byte) (int, error) {
	f.writes++
	f.writeBytes += len(p)
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.Buffer.Write(p)
}

func (f *csvTestFile) Close() error {
	f.closes++
	return f.closeErr
}

func TestWriteCSVFinalFlushError(t *testing.T) {
	wantErr := errors.New("controlled final flush failure")
	file := &csvTestFile{writeErr: wantErr}
	err := writeCSVTo(file, []card{{Group: "help", Sequence: 1, Name: "small buffered card"}})
	if !errors.Is(err, wantErr) {
		t.Errorf("writeCSVTo error = %v; want final Flush error %v", err, wantErr)
	}
	if file.writes != 1 || file.writeBytes >= 4096 {
		t.Errorf("underlying writes=%d bytes=%d; want one final Flush of less than the 4096-byte buffer", file.writes, file.writeBytes)
	}
	if file.closes != 1 {
		t.Errorf("Close calls = %d; want 1", file.closes)
	}
	t.Logf("final-flush-only sink failure: writes=%d bytes=%d closes=%d returned=%v", file.writes, file.writeBytes, file.closes, err)
}

func TestWriteCSVWriteAndCloseErrors(t *testing.T) {
	writeErr := errors.New("controlled write failure")
	closeErr := errors.New("controlled close failure")
	for _, tc := range []struct {
		name     string
		cardName string
		writeErr error
		closeErr error
	}{
		{name: "during-write", cardName: strings.Repeat("x", 8192), writeErr: writeErr},
		{name: "close-only", cardName: "small card", closeErr: closeErr},
		{name: "flush-and-close", cardName: "small card", writeErr: writeErr, closeErr: closeErr},
		{name: "write-and-close", cardName: strings.Repeat("x", 8192), writeErr: writeErr, closeErr: closeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := &csvTestFile{writeErr: tc.writeErr, closeErr: tc.closeErr}
			err := writeCSVTo(file, []card{{Name: tc.cardName}})
			for _, want := range []error{tc.writeErr, tc.closeErr} {
				if want != nil && !errors.Is(err, want) {
					t.Errorf("error = %v; missing %v", err, want)
				}
			}
			if file.closes != 1 {
				t.Errorf("Close calls = %d; want 1", file.closes)
			}
		})
	}
}

func TestWriteCSVFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.csv")
	cards := []card{{Group: "help", Sequence: 1, Name: "card, with \"quote\"", Width: 1200, Height: 800, Bytes: 456}}
	if err := writeCSV(path, cards); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || len(rows[0]) != 15 || len(rows[1]) != 15 {
		t.Fatalf("CSV rows = %#v; want header and one card with 15 columns", rows)
	}
	if rows[0][0] != "group" || rows[0][14] != "html_bytes" || rows[1][0] != "help" || rows[1][1] != "1" || rows[1][2] != cards[0].Name || rows[1][6] != "1200" || rows[1][7] != "800" || rows[1][8] != "456" {
		t.Errorf("CSV rows = %#v; values or escaping changed", rows)
	}
	if err := writeCSV(filepath.Join(path, "missing.csv"), nil); err == nil {
		t.Error("creating a file beneath another file should fail")
	}
}
