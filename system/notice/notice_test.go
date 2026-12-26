package notice

import (
	"testing"

	"github.com/D-Modem/pbx/system/api"
)

// TestSurveyNotice checks the notice of a low survey score.
func TestSurveyNotice(t *testing.T) {
	data := map[string]any{"queue": "support", "member": "sip:201", "caller": "+15551234567", "scores": []int{2, 1}}
	n, ok := From(api.Event{Type: "queue.survey_low", Data: data}, 0)
	if !ok || n.Kind != Survey || n.Number != "support" || n.Text != "Low survey score [2 1] in queue support for sip:201, from +15551234567" {
		t.Fatalf("notice %+v %v", n, ok)
	}
}

// TestAnalyticsNotice checks the notice of a call analysis with alerts.
func TestAnalyticsNotice(t *testing.T) {
	data := map[string]any{"queue": "support", "agent": "sip:201", "caller": "+15551234567", "alerts": []string{"cancel", "sentiment"}}
	n, ok := From(api.Event{Type: "call.analytics_alert", Data: data}, 0)
	if !ok || n.Kind != Analytics || n.Number != "support" || n.Text != "Call alert (cancel, sentiment): +15551234567 with sip:201 in queue support" {
		t.Fatalf("notice %+v %v", n, ok)
	}
}
