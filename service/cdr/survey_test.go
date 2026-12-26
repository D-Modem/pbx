package cdr

import (
	"fmt"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// TestSurveyArgs checks the values of the survey columns.
func TestSurveyArgs(t *testing.T) {
	for _, tc := range []struct {
		in   module.SurveyNote
		want string
	}{
		{module.SurveyNote{}, "[<nil> <nil> <nil>]"},
		{module.SurveyNote{Scores: []int{0, 0}, Member: "sip:201"}, "[0,0 <nil> {sip:201 true}]"},
		{module.SurveyNote{Scores: []int{5, 4, 0}, Member: "sip:201"}, "[5,4,0 450 {sip:201 true}]"},
	} {
		if got := fmt.Sprint(surveyArgs(tc.in)); got != tc.want {
			t.Errorf("%+v: %s, want %s", tc.in, got, tc.want)
		}
	}
}
