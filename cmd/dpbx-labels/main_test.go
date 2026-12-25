package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestRun checks the list, a PDF on standard output and the errors.
func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-list"}, nil, &out); err != nil || !strings.Contains(out.String(), "cisco-spa500s") || !strings.Contains(out.String(), "tabloid") {
		t.Fatalf("list: %v\n%s", err, out.String())
	}

	out.Reset()
	in := strings.NewReader("Reception|200\nSales|300\n")
	if err := run([]string{"-phone", "snom-320", "-keys", "-", "-paper", "a4", "-brand", "Acme", "-o", "-"}, in, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("%PDF-1.4")) || !bytes.Contains(out.Bytes(), []byte("(Sales) Tj")) {
		t.Fatal("no PDF with the labels")
	}

	for _, args := range [][]string{
		{"-o", "-"},
		{"-phone", "no-such", "-o", "-"},
		{"-phone", "snom-320"},
		{"-phone", "snom-320", "-paper", "foolscap", "-o", "-"},
		{"-phone", "snom-320", "-brand-color", "red", "-o", "-"},
	} {
		if err := run(args, nil, &bytes.Buffer{}); err == nil {
			t.Errorf("%v gives no error", args)
		}
	}
}
