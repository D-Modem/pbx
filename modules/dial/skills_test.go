package dial

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// skillQueue makes a queue whose members have skills.
//
//   - skills: the skills of each member, in the order of the members.
func skillQueue(cfg QueueConfig, skills ...Skills) *queue {
	all := map[string]Skills{}
	for i, sk := range skills {
		all[fmt.Sprintf("sip:%d", 201+i)] = sk
	}
	q := &queue{now: time.Now, cfg: cfg, skills: all, changed: make(chan struct{}), last: -1, pick: bestSkill}
	for i := range skills {
		q.add(fmt.Sprintf("sip:%d", 201+i), false)
	}
	return q
}

// targetsOf returns the targets of members.
func targetsOf(ms []*qmember) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.target
	}
	return out
}

// TestSkillsFree checks that only the members with the skills at the
// level are free for a caller, and that any member is free after the
// relax time.
func TestSkillsFree(t *testing.T) {
	q := skillQueue(QueueConfig{Relax: 60}, Skills{"es": 2}, Skills{"es": 5, "billing": 1}, nil)
	now := time.Now()
	q.now = func() time.Time { return now }
	w := q.join(0, Skills{"es": 3})
	if got := targetsOf(q.free(w)); !slices.Equal(got, []string{"sip:202"}) {
		t.Fatalf("free %v, want sip:202", got)
	}
	if got := targetsOf(q.free(nil)); len(got) != 3 {
		t.Fatalf("free with no needs %v", got)
	}
	now = now.Add(time.Minute)
	if got := targetsOf(q.free(w)); len(got) != 3 {
		t.Fatalf("free after the relax time %v", got)
	}
}

// TestSkillsTake checks that a caller who waits first keeps only the
// members that can take its call: a later caller with other needs gets
// a different free member.
func TestSkillsTake(t *testing.T) {
	q := skillQueue(QueueConfig{}, Skills{"es": 3}, Skills{"fr": 3})
	first := q.join(0, Skills{"es": 1})
	second := q.join(0, Skills{"fr": 1})
	third := q.join(0, Skills{"es": 1})
	ms, _, _ := q.take(second)
	if got := targetsOf(ms); !slices.Equal(got, []string{"sip:202"}) {
		t.Fatalf("the second caller rings %v, want sip:202", got)
	}
	if ms, _, _ := q.take(third); ms != nil {
		t.Fatalf("the third caller rings %v before the first", targetsOf(ms))
	}
	if ms, _, _ := q.take(first); !slices.Equal(targetsOf(ms), []string{"sip:201"}) {
		t.Fatalf("the first caller rings %v", targetsOf(ms))
	}
}

// TestBestSkill checks that the strategy "skills" rings the member with
// the highest levels, and the member that waits longest of equal ones.
func TestBestSkill(t *testing.T) {
	q := skillQueue(QueueConfig{}, Skills{"es": 2, "billing": 2}, Skills{"es": 5}, Skills{"es": 3, "billing": 3}, Skills{"es": 3, "billing": 3})
	q.members[2].lastEnd = time.Now()
	w := &waiter{needs: Skills{"es": 1, "billing": 1}}
	if got := bestSkill(q, w, q.members)[0].target; got != "sip:204" {
		t.Fatalf("rings %s, want sip:204", got)
	}
	if got := bestSkill(q, &waiter{needs: Skills{"es": 1}}, q.members)[0].target; got != "sip:202" {
		t.Fatalf("rings %s, want sip:202", got)
	}
}

// TestSkillOptions checks the route option "skill=" and the merge with
// the needs of the queue.
func TestSkillOptions(t *testing.T) {
	var o options
	if err := parseQueueOptions(&o, []string{"skill=es:4", "skill=vip"}); err != nil {
		t.Fatal(err)
	}
	got := mergeNeeds(Skills{"es": 1, "billing": 2}, o.needs)
	want := Skills{"es": 4, "billing": 2, "vip": 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("needs %v, want %v", got, want)
	}
	if mergeNeeds(nil, nil) != nil {
		t.Error("no needs must give nil")
	}
	for _, bad := range []string{"skill=", "skill=es:0", "skill=es:x", "skill=:2"} {
		if parseQueueOptions(&options{}, []string{bad}) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

// TestSkillConfig checks the errors of the skill configuration.
func TestSkillConfig(t *testing.T) {
	for _, c := range []Config{
		{Skills: map[string]Skills{"sip:201": {"es": 0}}},
		{Queues: map[string]QueueConfig{"q": {Needs: Skills{"es": -1}}}},
		{Queues: map[string]QueueConfig{"q": {Relax: -1}}},
		{Queues: map[string]QueueConfig{"q": {Survey: &SurveyConfig{}}}},
		{Queues: map[string]QueueConfig{"q": {Survey: &SurveyConfig{Questions: []string{"a"}, Scale: 10}}}},
		{Queues: map[string]QueueConfig{"q": {Goal: &module.TeamGoal{Calls: -1}}}},
	} {
		sw := core.NewSwitch(slog.New(slog.DiscardHandler))
		raw, _ := json.Marshal(c)
		if _, err := module.Load("app.queue", sw.Host("app.queue", func(v any) error { return json.Unmarshal(raw, v) })); err == nil {
			t.Errorf("no error for %s", raw)
		}
	}
}

// BenchmarkSkillsTake measures one try of the last of 20 waiting callers
// in a queue of 50 members, where each caller needs one of 5 skills and
// the callers before it do not ring.
func BenchmarkSkillsTake(b *testing.B) {
	names := []string{"es", "fr", "de", "billing", "tech"}
	var skills []Skills
	for i := range 50 {
		skills = append(skills, Skills{names[i%5]: 1 + i%5, names[(i+1)%5]: 2})
	}
	q := skillQueue(QueueConfig{}, skills...)
	var w *waiter
	for i := range 20 {
		w = q.join(0, Skills{names[i%5]: 1})
	}
	b.ReportAllocs()
	for b.Loop() {
		ms, _, _ := q.take(w)
		q.untake(w, ms, "")
	}
}

// fakeEvents keeps the events of an app.
type fakeEvents struct {
	mu   sync.Mutex
	list []any
}

// Event keeps one event.
func (e *fakeEvents) Event(_ string, data any) {
	e.mu.Lock()
	e.list = append(e.list, data)
	e.mu.Unlock()
}

// TestQueueSurvey checks that a caller whose member hangs up first
// answers the survey, and that the scores go to the call record and to
// the event.
func TestQueueSurvey(t *testing.T) {
	leg := newLeg("201")
	a, _, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201"},
		Survey: &SurveyConfig{Questions: []string{"Agent?", "Call?", "Again?"}, Timeout: 1}},
		map[string]behaviour{"sip:201": answerAfter(0, leg)})
	ev := &fakeEvents{}
	a.events = ev
	call := newCall()
	notes := &module.Notes{}
	done := make(chan error, 1)
	go func() { done <- a.Run(module.WithNotes(context.Background(), notes), call, []string{"q", "nocn"}) }()
	waitAnswer(t, call)
	waitFor(t, "member on the call", func() bool { return a.Queues()[0].Members[0].State == StateOnCall })
	leg.drop()
	// The member leaves "on the call" only after the bridge ends, so no
	// reader of the bridge can take the keys of the survey.
	waitFor(t, "end of the bridge", func() bool { return a.Queues()[0].Members[0].State != StateOnCall })
	// The answers: 4, then a key that is not on the scale, then no key.
	key(call.pipe, '4', 100)
	key(call.pipe, '8', 200)
	select {
	case err := <-done:
		if err != nil || call.Cause != 16 {
			t.Fatalf("survey: %v, cause %d", err, call.Cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the survey did not end")
	}
	s := notes.Survey()
	if !slices.Equal(s.Scores, []int{4, 0, 0}) || s.Member != "sip:201" {
		t.Fatalf("survey %+v", s)
	}
	if m, ok := s.Mean(); !ok || m != 4 {
		t.Errorf("mean %v %v", m, ok)
	}
	if len(ev.list) != 1 || ev.list[0].(SurveyEvent).Queue != "q" {
		t.Errorf("events %+v", ev.list)
	}
	if a.Queues()[0].Members[0].Busy {
		t.Error("the member is busy during the survey")
	}
}
