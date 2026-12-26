package dial

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Skills are the skills of one queue member and their levels, for
// example {"spanish": 5, "billing": 3}. A higher level is a better
// skill.
type Skills map[string]int

// checkSkills checks the levels of the skills of the members.
//
//   - all: the skills of each member target, from Config.Skills.
func checkSkills(all map[string]Skills) error {
	for target, sk := range all {
		for name, lvl := range sk {
			if name == "" || lvl < 1 {
				return fmt.Errorf("app.queue: skills of %q: %q needs a level of 1 or more", target, name)
			}
		}
	}
	return nil
}

// checkNeeds checks the skills that the callers of a queue need.
func checkNeeds(needs Skills) error {
	for name, lvl := range needs {
		if name == "" || lvl < 1 {
			return fmt.Errorf("needs: %q needs a level of 1 or more", name)
		}
	}
	return nil
}

// parseSkill reads the route option "skill=name" or "skill=name:level"
// and adds the skill to needs. A skill with no level needs level 1.
//
//   - v: the text after "skill=".
func parseSkill(needs Skills, v string) error {
	name, lvl, hasLevel := strings.Cut(v, ":")
	level := 1
	if hasLevel {
		n, err := strconv.Atoi(lvl)
		if err != nil {
			return fmt.Errorf("app.queue: bad option %q", "skill="+v)
		}
		level = n
	}
	if name == "" || level < 1 {
		return fmt.Errorf("app.queue: bad option %q", "skill="+v)
	}
	needs[name] = level
	return nil
}

// mergeNeeds returns the skills that a caller needs: the needs of the
// queue, changed and extended by the needs of the route. It returns
// nil when the caller needs no skill.
func mergeNeeds(queue, route Skills) Skills {
	if len(queue) == 0 && len(route) == 0 {
		return nil
	}
	out := maps.Clone(queue)
	if out == nil {
		out = Skills{}
	}
	maps.Copy(out, route)
	return out
}

// relaxed tells if a waiter waited so long that it can take any
// member: the "relax" time of the queue is over.
func (q *queue) relaxed(w *waiter) bool {
	return q.cfg.Relax > 0 && q.now().Sub(w.since) >= time.Duration(q.cfg.Relax)*time.Second
}

// qualifies tells if a member can take the call of a waiter: it has
// each skill that the waiter needs, at the level or higher. Any member
// qualifies for a nil waiter, for a waiter with no needs, and for a
// waiter after the relax time. Only its member qualifies for a waiter
// that a member picked.
func (q *queue) qualifies(m *qmember, w *waiter) bool {
	if w != nil && w.picked != "" {
		return m.target == w.picked // a picked caller rings only its member
	}
	if w == nil || len(w.needs) == 0 {
		return true
	}
	for name, lvl := range w.needs {
		if m.skills[name] < lvl {
			return q.relaxed(w)
		}
	}
	return true
}

// skillScore returns how well a member fits a waiter: the sum of the
// levels of the member for the skills that the waiter needs.
func skillScore(m *qmember, w *waiter) int {
	if w == nil {
		return 0
	}
	score := 0
	for name := range w.needs {
		score += m.skills[name]
	}
	return score
}

// bestSkill is the strategy "skills": it rings the free member with the
// best skill score for the waiter. Of equal members, the member whose
// last queue call ended first rings.
func bestSkill(_ *queue, w *waiter, free []*qmember) []*qmember {
	return []*qmember{slices.MinFunc(free, func(a, b *qmember) int {
		if sa, sb := skillScore(a, w), skillScore(b, w); sa != sb {
			return sb - sa // the higher score first
		}
		return a.lastEnd.Compare(b.lastEnd)
	})}
}
