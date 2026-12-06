package source

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"

	"github.com/openccu-lite/lite-addon-notify/internal/engine"
)

func wantedList(w map[string]bool) []string {
	out := make([]string, 0, len(w))
	for k := range w {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// filterOf narrows the stream to the rules' interfaces, addresses and datapoints. The stream
// combines the three with AND, so it may carry a few more values than the rules watch (rule A's
// address with rule B's datapoint); the engine takes only its own.
func filterOf(w map[string]bool) litesource.Filter {
	set := [3]map[string]bool{{}, {}, {}}
	for k := range w {
		for i, p := range strings.SplitN(k, "|", 3) {
			set[i][p] = true
		}
	}
	list := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	return litesource.Filter{Interfaces: list(set[0]), Addresses: list(set[1]), Keys: list(set[2])}
}

// datapointLoop keeps lite-rpc's event stream open while datapoint rules exist: the values
// of the watched datapoints from the state store first, then their events. No rule, no stream.
func (s *Sources) datapointLoop(ctx context.Context) {
	for ctx.Err() == nil {
		wanted := engine.Wanted(s.o.Config())
		s.mu.Lock()
		s.state["datapoints"].Watching = len(wanted)
		s.state["datapoints"].Stream = false
		s.mu.Unlock()
		if len(wanted) == 0 || s.o.Lite == nil {
			s.setState("datapoints", nil, nil)
			select {
			case <-ctx.Done():
				return
			case <-s.dpKick:
			}
			continue
		}
		s.watch(ctx, wanted)
	}
}

// watch reads the wanted datapoints until the rules change or ctx ends.
func (s *Sources) watch(ctx context.Context, wanted map[string]bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := strings.Join(wantedList(wanted), "\n")
	f := filterOf(wanted)
	s.RefreshNames(ctx)
	// the descriptions say which datapoints are lists; an interface that is not up yet (an
	// addon's own, after a restart of the system) is asked again, ever more rarely
	described := s.describe(ctx, wanted)
	retry := 15 * time.Second
	again := time.NewTimer(retry)
	defer again.Stop()
	seed := func() (string, bool) {
		snap, err := s.o.Lite.State(ctx, f)
		if err != nil {
			s.setState("datapoints", err, nil)
			return "", false
		}
		now := s.o.Now()
		for _, e := range snap.Entries {
			// the store's last key press is history, not a press: only an event is one
			if !wanted[e.Interface+"|"+e.Address+"|"+e.Key] || !e.Confirmed || engine.Momentary(e.Key) {
				continue
			}
			at := e.LC
			if at.IsZero() {
				at = e.TS
			}
			s.o.Engine.Value(e.Interface, e.Address, e.Key, e.Value, at, now)
		}
		s.setState("datapoints", nil, func(st *State) { st.Stream = true })
		return snap.EventID, true
	}
	id, ok := seed()
	if !ok {
		select {
		case <-ctx.Done():
		case <-s.dpKick:
		case <-time.After(15 * time.Second):
		}
		return
	}
	events := s.o.Lite.Events(ctx, f, id)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.dpKick:
			if strings.Join(wantedList(engine.Wanted(s.o.Config())), "\n") != key {
				return
			}
		case <-again.C:
			if described {
				continue
			}
			if described = s.describe(ctx, wanted); described {
				// a comparison with a list entry's name can be judged now
				if _, ok := seed(); ok {
					s.wake()
				}
				continue
			}
			retry = min(2*retry, 10*time.Minute)
			again.Reset(retry)
		case m, open := <-events:
			if !open {
				return
			}
			switch {
			case m.Event != nil && (m.Type == "event" || m.Type == "state"):
				e := m.Event
				// a "state" message is the store's sweep telling a value it read, not an event
				if wanted[e.Interface+"|"+e.Address+"|"+e.Key] && !(m.Type == "state" && engine.Momentary(e.Key)) {
					now := s.o.Now()
					at := e.TS
					if at.IsZero() {
						at = now
					}
					s.o.Engine.Value(e.Interface, e.Address, e.Key, e.Value, at, now)
					s.wake()
				}
			case m.Resync != nil:
				if _, ok := seed(); ok {
					s.wake()
				}
			}
		}
	}
}

// describe reads the datapoint descriptions of the watched channels; false while one is missing.
func (s *Sources) describe(ctx context.Context, wanted map[string]bool) bool {
	byIface := map[string]map[string]bool{}
	for k := range wanted {
		p := strings.SplitN(k, "|", 3)
		if byIface[p[0]] == nil {
			byIface[p[0]] = map[string]bool{}
		}
		byIface[p[0]][p[1]] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	descs := map[string]litesource.Paramset{}
	complete := true
	for iface, set := range byIface {
		addrs := make([]string, 0, len(set))
		for a := range set {
			addrs = append(addrs, a)
		}
		sort.Strings(addrs)
		keys, sets, err := s.o.Lite.Descriptions(ctx, iface, addrs)
		if err != nil {
			complete = false
			continue
		}
		for _, a := range addrs {
			if ps, ok := sets[keys[a]]; ok && keys[a] != "" && ps != nil {
				descs[iface+"|"+a] = ps
			} else {
				complete = false
			}
		}
	}
	s.mu.Lock()
	// what an earlier read knew stays known while the interface does not answer
	for iface, set := range byIface {
		for addr := range set {
			if _, ok := descs[iface+"|"+addr]; !ok {
				if old, had := s.descs[iface+"|"+addr]; had {
					descs[iface+"|"+addr] = old
				}
			}
		}
	}
	s.descs = descs
	s.mu.Unlock()
	return complete
}

// listName answers a list datapoint's entry for a value: VALUE_LIST's name at the number.
func listName(d litesource.ParamDesc, raw json.RawMessage) string {
	if len(d.ValueList) == 0 {
		return ""
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil || f < 0 || f != float64(int(f)) || int(f) >= len(d.ValueList) {
		return ""
	}
	return d.ValueList[int(f)]
}

// ValueName answers the name of a list datapoint's value, "" for a datapoint that is no list or
// that no description is known of.
func (s *Sources) ValueName(iface, address, key string, raw json.RawMessage) string {
	s.mu.Lock()
	d, ok := s.descs[iface+"|"+address][key]
	s.mu.Unlock()
	if !ok {
		return ""
	}
	return listName(d, raw)
}

// Datapoint is one datapoint of a channel as the rule's form shows it.
type Datapoint struct {
	Key  string `json:"key"`
	Type string `json:"type"`
	Unit string `json:"unit,omitempty"`
	// List holds a list datapoint's entries: the value is the entry's number.
	List []string `json:"list,omitempty"`
}

// Datapoints lists what a channel's description says of its datapoints that can be read or
// report events.
func (s *Sources) Datapoints(ctx context.Context, iface, address string) ([]Datapoint, error) {
	out := []Datapoint{}
	if s.o.Lite == nil {
		return out, nil
	}
	keys, sets, err := s.o.Lite.Descriptions(ctx, iface, []string{address})
	if err != nil {
		return nil, err
	}
	for key, d := range sets[keys[address]] {
		if d.Operations&5 == 0 {
			continue
		}
		out = append(out, Datapoint{Key: key, Type: d.Type, Unit: d.Unit, List: d.ValueList})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (s *Sources) wake() {
	if s.OnEvent != nil {
		s.OnEvent()
	}
}

// RefreshNames reads the names and rooms from the metadata.
func (s *Sources) RefreshNames(ctx context.Context) {
	if s.o.Lite == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	n, err := s.o.Lite.Names(ctx)
	if err != nil {
		s.o.Log("the names could not be read: %v", err)
		return
	}
	s.mu.Lock()
	s.names = n
	s.mu.Unlock()
}

// Describe answers a channel's name and rooms: the channel's own, else the device's.
func (s *Sources) Describe(iface, address, lang string) (string, []string) {
	s.mu.Lock()
	n := s.names
	s.mu.Unlock()
	if n == nil {
		return "", nil
	}
	name := n.Name(iface, address)
	rooms := n.RoomNames(iface, address, lang)
	if dev, ch, isChannel := strings.Cut(address, ":"); isChannel {
		if name == "" {
			if dn := n.Name(iface, dev); dn != "" {
				name = dn + ":" + ch
			}
		}
		if len(rooms) == 0 {
			rooms = n.RoomNames(iface, dev, lang)
		}
	}
	return name, rooms
}

// Device is a channel or device for the page's picker.
type Device struct {
	Interface string   `json:"interface"`
	Address   string   `json:"address"`
	Name      string   `json:"name"`
	Rooms     []string `json:"rooms"`
	// Keys are the datapoints the state store holds for it, with their values.
	Keys []DeviceKey `json:"keys"`
}

// DeviceKey is one datapoint of a Device.
type DeviceKey struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

// Devices lists the named devices and channels with the datapoints the state store knows.
func (s *Sources) Devices(ctx context.Context, lang string) ([]Device, error) {
	if s.o.Lite == nil {
		return []Device{}, nil
	}
	s.RefreshNames(ctx)
	snap, err := s.o.Lite.State(ctx, litesource.Filter{})
	if err != nil {
		return nil, err
	}
	byRef := map[string]*Device{}
	for _, e := range snap.Entries {
		ref := e.Interface + "." + e.Address
		d := byRef[ref]
		if d == nil {
			name, rooms := s.Describe(e.Interface, e.Address, lang)
			if rooms == nil {
				rooms = []string{}
			}
			d = &Device{Interface: e.Interface, Address: e.Address, Name: name, Rooms: rooms}
			byRef[ref] = d
		}
		var v any
		_ = jsonUnmarshal(e.Value, &v)
		d.Keys = append(d.Keys, DeviceKey{Key: e.Key, Value: v})
	}
	out := make([]Device, 0, len(byRef))
	for _, d := range byRef {
		sort.Slice(d.Keys, func(i, j int) bool { return d.Keys[i].Key < d.Keys[j].Key })
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if (an == "") != (bn == "") {
			return an != ""
		}
		if an != bn {
			return an < bn
		}
		return a.Interface+a.Address < b.Interface+b.Address
	})
	return out, nil
}
