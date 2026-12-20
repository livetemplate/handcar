package library

import "slices"

// ChangedRules are the rules of the built-in guide (plain.Rules) that the
// accepted learnings in ls stand in for, in a text of kind: what the reviewer
// wants instead, by the rule's ID. A lesson about one kind of agent text
// changes a rule for that kind only. ls is newest first, so the newest lesson
// about a rule speaks for it.
func ChangedRules(ls []Learning, kind string) map[string]string {
	var out map[string]string
	for _, l := range ls {
		if l.Status != StatusAccepted {
			continue
		}
		if a, ok := AgentTextFor(l.Scope); ok && a.Kind != kind {
			continue
		}
		for _, id := range l.Changes {
			if _, ok := out[id]; ok {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[id] = l.Text
		}
	}
	return out
}

// Accepted are the accepted learnings among ls.
func Accepted(ls []Learning) []Learning {
	return slices.DeleteFunc(slices.Clone(ls), func(l Learning) bool { return l.Status != StatusAccepted })
}
