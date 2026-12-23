package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"text/tabwriter"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/prompt/fetch"
	"github.com/D-Modem/pbx/module"
)

// runFetchPrompts is "dpbx -fetch-prompts". It lists the catalogue, or
// downloads the sets of spec into dir.
//
//   - spec: "list", or set IDs and languages separated by commas (see
//     fetch.Find).
//   - dir: the prompt folder.
//   - out: where to write the list and the progress.
func runFetchPrompts(ctx context.Context, spec, dir string, out io.Writer) error {
	if spec == "list" {
		return printCatalogue(out)
	}
	sets, err := fetch.Find(spec)
	if err != nil {
		return err
	}
	f := &fetch.Fetcher{Log: out}
	for _, s := range sets {
		if _, err := f.Fetch(ctx, dir, s); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "The licenses of the prompts are in %s/%s. Keep it with the prompts.\n", dir, fetch.NoticeFile)
	return nil
}

// printCatalogue writes one line for each set of the catalogue.
func printCatalogue(out io.Writer) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SET\tFOLDER\tMB\tLICENSE\tTITLE")
	for _, s := range fetch.Catalogue {
		fmt.Fprintf(w, "%s\t%s\t%.0f\t%s\t%s\n", s.ID, s.Language, float64(s.Size)/1e6, s.License.Name, s.Title)
	}
	return w.Flush()
}

// prompts returns the voice prompts of the configuration. With no
// "prompts" object, it uses the default folder if it exists. It
// returns nil for no prompts; then the voice apps use speech.
//
//   - cfg: the "prompts" object; nil for none.
func prompts(cfg *prompt.LibraryConfig, log *slog.Logger) module.Prompts {
	if cfg == nil {
		if _, err := os.Stat(prompt.DefaultDir); err != nil {
			return nil
		}
		cfg = &prompt.LibraryConfig{}
	}
	lib := prompt.NewLibrary(*cfg)
	if cfg.Dir != "" {
		if _, err := os.Stat(cfg.Dir); err != nil {
			log.Warn("dpbx: the prompt folder is missing; run dpbx -fetch-prompts", "dir", cfg.Dir)
		}
	}
	return lib
}
