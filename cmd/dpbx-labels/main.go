// Command dpbx-labels makes a PDF of the paper key labels of a phone.
//
// It uses the templates of package keylabels, the same as the Key
// labels page of the web GUI. docs/key-labels.md tells how to use it.
//
//	dpbx-labels -list
//	dpbx-labels -phone snom-320 -keys keys.txt -paper a4 -o labels.pdf
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/D-Modem/pbx/service/keylabels"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "dpbx-labels:", err)
		os.Exit(1)
	}
}

// run reads the options and writes the list or the PDF.
//
//   - args: the command-line arguments, with no program name.
//   - stdin: the labels for "-keys -".
//   - stdout: the list, or the PDF for "-o -".
func run(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("dpbx-labels", flag.ContinueOnError)
	list := fs.Bool("list", false, "list the phones (templates) and the paper sizes, and stop")
	templates := fs.String("templates", "", "a `folder` of more templates (*.json)")
	phone := fs.String("phone", "", "the template `name` of the phone, from -list")
	keysFile := fs.String("keys", "", `the labels `+"`file`"+`: one key on each line, "|" between the lines of one label; "-" for standard input`)
	paperName := fs.String("paper", "letter", `the paper: a name from -list, or "WxH" in mm, or "WxHin" in inches`)
	landscape := fs.Bool("landscape", false, "turn the paper")
	copies := fs.Int("copies", 1, "the number of sets of strips")
	brandName := fs.String("brand", "", "the company name")
	brandColor := fs.String("brand-color", "", "the brand colour, #rrggbb")
	brandLogo := fs.String("brand-logo", "", "a PNG, JPEG or GIF `file`: the company logo")
	out := fs.String("o", "", `the PDF `+"`file`"+`; "-" for standard output`)
	if err := fs.Parse(args); err != nil {
		return err
	}

	cat, err := keylabels.Load(*templates)
	if err != nil {
		return err
	}
	if *list {
		return printList(stdout, cat)
	}
	t := cat.Template(*phone)
	switch {
	case *phone == "":
		return errors.New("give -phone (see -list)")
	case t == nil:
		return fmt.Errorf("no phone %q (see -list)", *phone)
	case *out == "":
		return errors.New("give -o")
	}

	paper, err := keylabels.ParsePaper(*paperName, *landscape)
	if err != nil {
		return err
	}
	keys, err := readKeys(*keysFile, stdin)
	if err != nil {
		return err
	}
	brand := &keylabels.Brand{Name: *brandName}
	if brand.Color, err = keylabels.ParseColor(*brandColor); err != nil {
		return err
	}
	if *brandLogo != "" {
		b, err := os.ReadFile(*brandLogo)
		if err == nil {
			brand.Logo, err = keylabels.DecodeLogo(b)
		}
		if err != nil {
			return err
		}
	}

	var pdf bytes.Buffer
	if err := keylabels.Render(&pdf, t, keys, keylabels.Options{Paper: paper, Copies: *copies, Brand: brand}); err != nil {
		return err
	}
	if *out == "-" {
		_, err = pdf.WriteTo(stdout)
		return err
	}
	return os.WriteFile(*out, pdf.Bytes(), 0o644)
}

// readKeys reads the labels file; "" gives no labels (empty strips).
func readKeys(name string, stdin io.Reader) ([]keylabels.Key, error) {
	var b []byte
	var err error
	switch name {
	case "":
		return nil, nil
	case "-":
		b, err = io.ReadAll(stdin)
	default:
		b, err = os.ReadFile(name)
	}
	if err != nil {
		return nil, err
	}
	return keylabels.ParseKeys(string(b)), nil
}

// printList writes the templates and the paper sizes.
func printList(w io.Writer, cat *keylabels.Catalog) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PHONE\tKEYS\tSTATUS\tMODELS")
	for _, t := range cat.Templates() {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", t.Name, t.Keys(), t.Status, t.Title())
	}
	fmt.Fprintln(tw, "\nPAPER\tSIZE (mm)")
	for _, p := range keylabels.Papers {
		fmt.Fprintf(tw, "%s\t%g x %g\n", p.Name, p.W, p.H)
	}
	return tw.Flush()
}
