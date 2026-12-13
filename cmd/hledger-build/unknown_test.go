package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLocation(t *testing.T) {
	tests := []struct {
		comment string
		file    string
		line    int
	}{
		{"location: /p/raw/2026/a.csv:3", "/p/raw/2026/a.csv", 3},
		{"\nlocation: /p/x:y/a.csv:12", "/p/x:y/a.csv", 12}, // colon in the path
		{"note\nlocation: a.journal:7", "a.journal", 7},
		{"no location here", "", 0},
	}
	for _, tc := range tests {
		file, line := parseLocation(tc.comment)
		if file != tc.file || line != tc.line {
			t.Errorf("parseLocation(%q) = %q, %d; want %q, %d", tc.comment, file, line, tc.file, tc.line)
		}
	}
}

func TestJoinAmount(t *testing.T) {
	tests := []struct{ qty, comm, want string }{
		{"20.01", "$", "$20.01"},
		{"-20.01", "$", "-$20.01"},
		{"8,50", "EUR", "8,50 EUR"},
		{"5", "", "5"},
		{"1", "€", "€1"},
	}
	for _, tc := range tests {
		if got := joinAmount(tc.qty, tc.comm); got != tc.want {
			t.Errorf("joinAmount(%q, %q) = %q, want %q", tc.qty, tc.comm, got, tc.want)
		}
	}
}

func TestMatcherRecord(t *testing.T) {
	tests := []struct {
		line string
		sep  rune
		want string
	}{
		{"1/16/2026,SUBWAY,-20.01", ',', "1/16/2026,SUBWAY,-20.01"},
		// Quotes and the whitespace outside them are removed, as hledger does.
		{`2023-01-01 ; "Acme, Inc. " ;  1,000`, ';', "2023-01-01,Acme, Inc. ,1,000"},
		{"a\tb\tc", '\t', "a,b,c"},
	}
	for _, tc := range tests {
		if got := matcherRecord(tc.line, tc.sep); got != tc.want {
			t.Errorf("matcherRecord(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestSeparatorFor(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.rules")
	semi := filepath.Join(dir, "semi.rules")
	tab := filepath.Join(dir, "tab.rules")
	_ = os.WriteFile(plain, []byte("skip 1\n"), 0o600)
	_ = os.WriteFile(semi, []byte("skip 1\nseparator ;\n"), 0o600)
	_ = os.WriteFile(tab, []byte("separator TAB\n"), 0o600)

	tests := []struct {
		data, rules string
		want        rune
	}{
		{"a.csv", plain, ','},
		{"a.tsv", plain, '\t'},
		{"a.ssv", plain, ';'},
		{"a.csv", semi, ';'},
		{"a.csv", tab, '\t'},
		{"a.csv", filepath.Join(dir, "missing.rules"), ','},
	}
	for _, tc := range tests {
		if got := separatorFor(tc.data, tc.rules); got != tc.want {
			t.Errorf("separatorFor(%s, %s) = %q, want %q", tc.data, filepath.Base(tc.rules), got, tc.want)
		}
	}
}

// printCSV is `hledger print unknown --locations -O csv` output for two
// transactions, one of them categorized posting by posting.
const printCSV = `"txnidx","date","date2","status","code","description","comment","account","amount","commodity","debit","credit","posting-status","posting-comment"
"2","2026-01-16","","","","SUBWAY","location: /proj/sources/bank/raw/2026/t.csv:3","assets:bank","-20.01","$","","20.01","",""
"2","2026-01-16","","","","SUBWAY","location: /proj/sources/bank/raw/2026/t.csv:3","expenses:unknown","20.01","$","20.01","","",""
"4","2026-03-05","","","","AMAZON DE EUR 8.50","location: /proj/sources/bank/raw/2026/t.csv:5","expenses:unknown","8.50","EUR","8.50","","",""
`

func TestParseUnknownCSV(t *testing.T) {
	txns, err := parseUnknownCSV([]byte(printCSV), "/proj")
	if err != nil {
		t.Fatalf("parseUnknownCSV: %v", err)
	}
	if len(txns) != 2 {
		t.Fatalf("got %d transactions, want 2 (one per unknown posting): %+v", len(txns), txns)
	}
	first := txns[0]
	if first.File != "sources/bank/raw/2026/t.csv" || first.Line != 3 ||
		first.Date != "2026-01-16" || first.Description != "SUBWAY" ||
		first.Account != "expenses:unknown" || first.Amount != "$20.01" {
		t.Errorf("first = %+v", first)
	}
	if txns[1].Amount != "8.50 EUR" || txns[1].Line != 5 {
		t.Errorf("second = %+v", txns[1])
	}

	if _, err := parseUnknownCSV([]byte(`"date","description"`+"\n"), "/proj"); err == nil {
		t.Error("want an error for output without the expected columns")
	}
}

func sampleUnknown() []unknownTxn {
	base := unknownTxn{
		Source: "bank", Rules: "sources/bank/main.rules",
		CategorizeIn: "sources/bank/categorization.rules", Account: "expenses:unknown",
	}
	mk := func(line int, date, desc, amt string) unknownTxn {
		t := base
		t.File, t.Line, t.Date, t.Description, t.Amount = "sources/bank/raw/t.csv", line, date, desc, amt
		t.Record = date + "," + desc + "," + amt
		return t
	}
	return []unknownTxn{
		mk(2, "2026-01-02", "APPLE.COM", "$1"),
		mk(3, "2026-01-03", "SUBWAY", "$5"),
		mk(4, "2026-01-04", "Subway", "$6"),
	}
}

func TestWriteUnknownText(t *testing.T) {
	var buf bytes.Buffer
	if err := writeUnknownText(&buf, sampleUnknown()); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"bank: 3 uncategorized",
		"add rules to:  sources/bank/categorization.rules",
		"SUBWAY (2)", // case-insensitive grouping
		"sources/bank/raw/t.csv:4",
		"2026-01-04,Subway,$6", // the record
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	// The most frequent description comes first.
	if strings.Index(out, "SUBWAY (2)") > strings.Index(out, "APPLE.COM (1)") {
		t.Errorf("SUBWAY (2) should come before APPLE.COM (1):\n%s", out)
	}

	buf.Reset()
	_ = writeUnknownText(&buf, nil)
	if !strings.Contains(buf.String(), "No uncategorized transactions") {
		t.Errorf("empty output = %q", buf.String())
	}
}

func TestWriteUnknownJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := writeUnknownJSON(&buf, sampleUnknown()); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(got) != 3 || got[0]["categorize_in"] != "sources/bank/categorization.rules" || got[0]["line"] != 2.0 {
		t.Errorf("JSON = %v", got)
	}

	buf.Reset()
	_ = writeUnknownJSON(&buf, nil)
	if strings.TrimSpace(buf.String()) != "[]" {
		t.Errorf("empty JSON = %q, want []", buf.String())
	}
}
