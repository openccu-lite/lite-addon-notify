package engine

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/openccu-lite/lite-addon-notify/internal/config"
	"github.com/openccu-lite/lite-addon-notify/internal/message"
	"github.com/openccu-lite/lite-addon-notify/internal/texts"
)

// sig identifies a condition: a rule whose condition changed starts with a clean memory.
func sig(d *config.Datapoint) string {
	return strings.Join([]string{d.Interface, d.Address, d.Key, d.Op, d.Value, strconv.Itoa(d.ForS)}, "|")
}

// Eval says whether a value meets a condition; ok is false for a value the operator cannot
// judge (a text against "greater than").
func Eval(d *config.Datapoint, raw json.RawMessage) (truth, ok bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false, false
	}
	num, isNum := 0.0, false
	switch x := v.(type) {
	case float64:
		num, isNum = x, true
	case bool:
		if x {
			num = 1
		}
		isNum = true
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil {
			num, isNum = f, true
		}
	}
	switch d.Op {
	case "true":
		if b, isBool := v.(bool); isBool {
			return b, true
		}
		return isNum && num != 0, isNum
	case "false":
		if b, isBool := v.(bool); isBool {
			return !b, true
		}
		return isNum && num == 0, isNum
	case "eq", "ne":
		var eq bool
		want, wantNum := config.Number(d.Value)
		switch {
		case isNum && wantNum:
			eq = num == want
		case isNum && (strings.EqualFold(d.Value, "true") || strings.EqualFold(d.Value, "false")):
			eq = (num != 0) == strings.EqualFold(d.Value, "true")
		default:
			s, isStr := v.(string)
			if !isStr {
				return false, false
			}
			eq = s == d.Value
		}
		return eq == (d.Op == "eq"), true
	}
	want, wantNum := config.Number(d.Value)
	if !isNum || !wantNum {
		return false, false
	}
	switch d.Op {
	case "gt":
		return num > want, true
	case "ge":
		return num >= want, true
	case "lt":
		return num < want, true
	case "le":
		return num <= want, true
	}
	return false, false
}

// Settle is how long a rule whose text names other datapoints waits after the last value it
// took: an interface reports the datapoints of one change one after the other (ALARM, then
// ALARM_KIND, then ALARM_SENSOR), and the message is to say all of them.
const Settle = 300 * time.Millisecond

// MaxRefs bounds the other datapoints a rule's texts may name.
const MaxRefs = 16

// A placeholder in a datapoint rule's text: {KEY} is the value of the datapoint KEY of the
// rule's channel; {KEY|A=x|B=y} says x for the value A, y for B and the value itself otherwise.
var placeholderRe = regexp.MustCompile(`\{([A-Z][A-Z0-9_]*)((?:\|[^|{}=]*=[^|{}]*)*)\}`)

// A rule's own templates name another datapoint as values.KEY.
var templateRefRe = regexp.MustCompile(`\bvalues\.([A-Z][A-Z0-9_]*)\b`)

// Refs lists the other datapoints of the rule's channel that its texts name: placeholders in
// what the message says, values.KEY in the title and body templates.
func Refs(r config.Rule) []string {
	d := r.Datapoint
	if d == nil || (!strings.Contains(d.Label, "{") && !strings.Contains(r.Title, "values.") && !strings.Contains(r.Body, "values.")) {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if k != d.Key && !seen[k] && len(out) < MaxRefs {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, m := range placeholderRe.FindAllStringSubmatch(d.Label, -1) {
		add(m[1])
	}
	for _, t := range []string{r.Title, r.Body} {
		for _, m := range templateRefRe.FindAllStringSubmatch(t, -1) {
			add(m[1])
		}
	}
	sort.Strings(out)
	return out
}

// Expand fills a text's placeholders from the values' texts; a datapoint nothing is known of
// is "?".
func Expand(text string, values map[string]string) string {
	if !strings.Contains(text, "{") {
		return text
	}
	return placeholderRe.ReplaceAllStringFunc(text, func(ph string) string {
		m := placeholderRe.FindStringSubmatch(ph)
		v, ok := values[m[1]]
		if !ok {
			return "?"
		}
		if m[2] != "" {
			for _, pair := range strings.Split(m[2][1:], "|") {
				if from, to, _ := strings.Cut(pair, "="); strings.TrimSpace(from) == v {
					return strings.TrimSpace(to)
				}
			}
		}
		return v
	})
}

// Momentary says whether a datapoint reports events rather than a state (a key press).
func Momentary(key string) bool { return strings.HasPrefix(key, "PRESS_") }

// Wanted answers the datapoints the enabled datapoint rules watch, as "interface|address|key".
func Wanted(c config.Config) map[string]bool {
	out := map[string]bool{}
	for _, r := range c.Rules {
		if r.Enabled && r.Source == config.SrcDatapoint && r.Datapoint != nil {
			out[r.Datapoint.Interface+"|"+r.Datapoint.Address+"|"+r.Datapoint.Key] = true
			for _, k := range Refs(r) {
				out[r.Datapoint.Interface+"|"+r.Datapoint.Address+"|"+k] = true
			}
		}
	}
	return out
}

// eval is Eval, and for a list datapoint a comparison with an entry's name ("is equal to PANIC").
func (e *Engine) eval(d *config.Datapoint, raw json.RawMessage) (truth, ok bool) {
	if (d.Op == "eq" || d.Op == "ne") && d.Value != "" && e.o.ValueName != nil {
		if _, isNum := config.Number(d.Value); !isNum {
			if n := e.o.ValueName(d.Interface, d.Address, d.Key, raw); n != "" {
				return (n == d.Value) == (d.Op == "eq"), true
			}
		}
	}
	return Eval(d, raw)
}

// text is a value as a message says it: a list's entry by its name, anything else as it is.
func (e *Engine) text(d *config.Datapoint, key string, raw json.RawMessage) string {
	if e.o.ValueName != nil {
		if n := e.o.ValueName(d.Interface, d.Address, key, raw); n != "" {
			return n
		}
	}
	return valueText(raw)
}

// shown is what a rule's message says of the datapoints now: its own and the ones its texts name.
func (e *Engine) shown(r config.Rule, st *dpState) map[string]string {
	d := r.Datapoint
	m := map[string]string{d.Key: e.text(d, d.Key, st.Value)}
	for _, k := range Refs(r) {
		if raw, ok := st.Extra[k]; ok {
			m[k] = e.text(d, k, raw)
		}
	}
	return m
}

// fireAt is when a rule whose condition holds since st.Since fires: when it has held long
// enough, and for a rule that names other datapoints not before their values have settled.
func fireAt(r config.Rule, st *dpState) time.Time {
	at := st.Since.Add(time.Duration(r.Datapoint.ForS) * time.Second)
	if !st.seen.IsZero() && len(Refs(r)) > 0 {
		if s := st.seen.Add(Settle); s.After(at) {
			at = s
		}
	}
	return at
}

// Value takes a datapoint's value: from the state store at start (at is since when it stands)
// or from the event stream. A rule whose condition becomes true starts its time; one that has
// held long enough fires at the next Tick; one that turns false after it fired is resolved.
func (e *Engine) Value(iface, address, key string, raw json.RawMessage, at, now time.Time) {
	c := e.o.Config()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range c.Rules {
		d := r.Datapoint
		if !r.Enabled || r.Source != config.SrcDatapoint || d == nil || d.Interface != iface || d.Address != address {
			continue
		}
		named := d.Key != key && contains(Refs(r), key)
		if d.Key != key && !named {
			continue
		}
		st := e.st.Datapoints[r.ID]
		if st == nil || st.Sig != sig(d) {
			st = &dpState{Sig: sig(d)}
			e.st.Datapoints[r.ID] = st
		}
		// another datapoint the rule's text names: remembered for the message, never judged
		if named {
			if !Momentary(key) {
				if st.Extra == nil {
					st.Extra = map[string]json.RawMessage{}
				}
				st.Extra[key] = append(json.RawMessage(nil), raw...)
				st.seen, e.dirty = now, true
			}
			continue
		}
		truth, ok := e.eval(d, raw)
		if !ok {
			continue
		}
		// a key press is an event, not a state: it is true every time and never turns false,
		// so every press that meets the condition is its own message, with nothing to resolve
		if Momentary(key) {
			if truth {
				ev := e.dpEvent(r, &dpState{Value: raw, Extra: st.Extra}, false, now, c)
				ev.Key, ev.Once = "dp/"+strconv.FormatInt(now.UnixNano(), 36), true
				e.handle(ev, now, c)
			}
			continue
		}
		st.Value = append(json.RawMessage(nil), raw...)
		st.seen, e.dirty = now, true
		if truth {
			if st.Since.IsZero() {
				st.Since = at
				if at.IsZero() || at.After(now) {
					st.Since = now
				}
			}
			continue
		}
		if st.Fired {
			e.handle(e.dpEvent(r, st, true, now, c), now, c)
		}
		st.Since, st.Fired, st.Shown = time.Time{}, false, nil
	}
}

func valueText(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return string(raw)
}

// dpEvent is a datapoint rule's event: named by the channel's name, saying the rule's label
// (or the value), with the room and since when below. A rule that fired says what it said then
// (st.Shown) when it is over or listed as open: by then the other datapoints may read otherwise.
func (e *Engine) dpEvent(r config.Rule, st *dpState, resolved bool, now time.Time, c config.Config) Event {
	d := r.Datapoint
	lang := c.Settings.Language
	name, rooms := d.Address, []string(nil)
	if e.o.Describe != nil {
		if n, rr := e.o.Describe(d.Interface, d.Address, lang); n != "" {
			name, rooms = n, rr
		} else {
			rooms = rr
		}
	}
	shown := st.Shown
	if shown == nil {
		shown = e.shown(r, st)
	}
	val := d.Key + " = " + e.text(d, d.Key, st.Value)
	text := strings.TrimSpace(Expand(d.Label, shown))
	if text == "" {
		text = val
	}
	detail := []string{}
	if d.Label != "" {
		detail = append(detail, val)
	}
	if len(rooms) > 0 {
		detail = append(detail, strings.Join(rooms, ", "))
	}
	if !resolved && !st.Since.IsZero() {
		detail = append(detail, texts.Since(lang, st.Since))
	}
	var v any
	_ = json.Unmarshal(st.Value, &v)
	values := make(map[string]string, len(shown))
	for k, s := range shown {
		values[k] = s
	}
	return Event{Source: config.SrcDatapoint, RuleID: r.ID, Key: "dp", Resolved: resolved, At: now,
		Item: message.Item{Title: name, Text: text, Detail: strings.Join(detail, " · "), Device: name, Interface: d.Interface, Address: d.Address, Rooms: rooms, Datapoint: d.Key, Value: v, Values: values, Since: st.Since, Link: d.Link}}
}

// openDatapoints lists the datapoint rules that hold now.
func (e *Engine) openDatapoints(c config.Config, lang string) []message.Item {
	var out []message.Item
	for _, r := range c.Rules {
		st := e.st.Datapoints[r.ID]
		if st == nil || !st.Fired || !r.Enabled || r.Source != config.SrcDatapoint || r.Datapoint == nil {
			continue
		}
		it := e.dpEvent(r, st, false, time.Time{}, c).Item
		it.Key = r.ID
		it.Line = it.Title + ": " + it.Text
		out = append(out, it)
	}
	return out
}

// OpenDatapoints lists the datapoint rules that hold now (the page's Status tab).
func (e *Engine) OpenDatapoints() []message.Item {
	c := e.o.Config()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.openDatapoints(c, c.Settings.Language)
}
