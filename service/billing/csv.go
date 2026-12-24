package billing

import (
	"encoding/csv"
	"io"
	"strconv"
	"time"
)

// csvHeader is the first line of WriteCSV.
var csvHeader = []string{"account", "started", "caller", "number", "trunk", "seconds", "rate", "cost", "currency"}

// WriteCSV writes one line for each call of the invoices, for a
// spreadsheet or an accounting program. The start is in RFC 3339, the
// rate is per minute, and a call with no rate has an empty rate.
func WriteCSV(w io.Writer, invoices []Invoice) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}
	for _, inv := range invoices {
		for _, l := range inv.Lines {
			rate := ""
			if l.Rated {
				rate = PerMinute(l.Rate)
			}
			secs := strconv.FormatInt(int64((l.Talk+time.Second-1)/time.Second), 10)
			if err := cw.Write([]string{inv.Account, l.Started.Format(time.RFC3339), l.Src, l.Number, l.Trunk, secs, rate, Money(l.Cost), inv.Currency}); err != nil {
				return err
			}
		}
	}
	cw.Flush()
	return cw.Error()
}
