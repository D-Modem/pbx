//go:build js && wasm

// Command wasm is the browser version of dpbx-labels: the key labels
// code of D-PBX, compiled to WebAssembly. The page in ../web calls it.
// The labels, the logo and the PDF stay in the browser.
//
// It sets the global object dpbxLabels with two functions:
//
//	dpbxLabels.list(templatesJSON) -> {templates, papers} or {error}
//	dpbxLabels.render(request, logo) -> {pdf: Uint8Array} or {error}
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"syscall/js"
	"testing/fstest"

	"github.com/D-Modem/pbx/service/keylabels"
)

func main() {
	js.Global().Set("dpbxLabels", js.ValueOf(map[string]any{
		"list":   js.FuncOf(list),
		"render": js.FuncOf(render),
	}))
	select {} // keep the functions alive
}

// templateInfo is one template in the answer of list.
type templateInfo struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Vendor string `json:"vendor"`
	Keys   int    `json:"keys"`
	Strips int    `json:"strips"`
	Status string `json:"status"`
	Source string `json:"source"`
	Note   string `json:"note"`
}

// catalog loads the built-in templates and the templates of the
// person: a JSON object of name to template.
func catalog(custom string) (*keylabels.Catalog, error) {
	files := fstest.MapFS{}
	if custom != "" {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(custom), &m); err != nil {
			return nil, err
		}
		for name, raw := range m {
			files[name+".json"] = &fstest.MapFile{Data: raw}
		}
	}
	return keylabels.LoadFS(files)
}

// fail returns an answer with an error.
func fail(err error) any { return js.ValueOf(map[string]any{"error": err.Error()}) }

// list returns the templates and the paper sizes as a JSON text.
//
//   - args[0]: the templates of the person as a JSON object, or "".
func list(_ js.Value, args []js.Value) any {
	c, err := catalog(argString(args, 0))
	if err != nil {
		return fail(err)
	}
	out := struct {
		Templates []templateInfo    `json:"templates"`
		Papers    []keylabels.Paper `json:"papers"`
	}{Papers: keylabels.Papers}
	for _, t := range c.Templates() {
		out.Templates = append(out.Templates, templateInfo{t.Name, t.Title(), t.Vendor, t.Keys(), len(t.Strips), t.Status, t.Source, t.Note})
	}
	b, _ := json.Marshal(out)
	return js.ValueOf(map[string]any{"json": string(b)})
}

// request is the form of the page, as JSON.
type request struct {
	Templates string `json:"templates"` // the templates of the person, as in list
	Template  string `json:"template"`
	Paper     string `json:"paper"`
	Landscape bool   `json:"landscape"`
	Copies    int    `json:"copies"`
	Keys      string `json:"keys"`
	Brand     string `json:"brand"`
	Color     string `json:"color"`
}

// render makes the PDF.
//
//   - args[0]: the request as a JSON text.
//   - args[1]: the logo file as a Uint8Array, or null.
func render(_ js.Value, args []js.Value) any {
	var req request
	if err := json.Unmarshal([]byte(argString(args, 0)), &req); err != nil {
		return fail(err)
	}
	c, err := catalog(req.Templates)
	if err != nil {
		return fail(err)
	}
	t := c.Template(req.Template)
	if t == nil {
		return fail(errNoPhone)
	}
	paper, err := keylabels.ParsePaper(req.Paper, req.Landscape)
	if err != nil {
		return fail(err)
	}
	brand := &keylabels.Brand{Name: req.Brand}
	if brand.Color, err = keylabels.ParseColor(req.Color); err != nil {
		return fail(err)
	}
	if len(args) > 1 && args[1].Truthy() {
		b := make([]byte, args[1].Get("length").Int())
		js.CopyBytesToGo(b, args[1])
		if brand.Logo, err = keylabels.DecodeLogo(b); err != nil {
			return fail(err)
		}
	}
	var pdf bytes.Buffer
	if err := keylabels.Render(&pdf, t, keylabels.ParseKeys(req.Keys), keylabels.Options{Paper: paper, Copies: max(req.Copies, 1), Brand: brand}); err != nil {
		return fail(err)
	}
	arr := js.Global().Get("Uint8Array").New(pdf.Len())
	js.CopyBytesToJS(arr, pdf.Bytes())
	return js.ValueOf(map[string]any{"pdf": arr})
}

// errNoPhone is the error of an unknown template.
var errNoPhone = errors.New("select a phone")

// argString returns argument i as a string, or "".
func argString(args []js.Value, i int) string {
	if i < len(args) && args[i].Type() == js.TypeString {
		return args[i].String()
	}
	return ""
}
