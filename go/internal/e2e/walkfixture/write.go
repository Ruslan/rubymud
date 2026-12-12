package walkfixture

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MarshalFixture writes one room, step or expectation entry per line: small,
// and a regenerated fixture diffs line by line.
func MarshalFixture(f *Fixture) ([]byte, error) {
	var b strings.Builder
	field := func(name string, v any, last bool) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "  %q: %s", name, data)
		if !last {
			b.WriteString(",")
		}
		b.WriteString("\n")
		return nil
	}
	list := func(indent, name string, n int, item func(int) any, last bool) error {
		fmt.Fprintf(&b, "%s%q: [", indent, name)
		for i := 0; i < n; i++ {
			data, err := json.Marshal(item(i))
			if err != nil {
				return err
			}
			b.WriteString("\n" + indent + "  ")
			b.Write(data)
			if i < n-1 {
				b.WriteString(",")
			}
		}
		if n > 0 {
			b.WriteString("\n" + indent)
		}
		b.WriteString("]")
		if !last {
			b.WriteString(",")
		}
		b.WriteString("\n")
		return nil
	}
	b.WriteString("{\n")
	for _, kv := range []struct {
		k string
		v any
	}{{"format", f.Format}, {"name", f.Name}, {"title", f.Title}, {"about", f.About}, {"zone", f.Zone}, {"start", f.Start}} {
		if err := field(kv.k, kv.v, false); err != nil {
			return nil, err
		}
	}
	if err := list("  ", "rooms", len(f.Rooms), func(i int) any { return f.Rooms[i] }, false); err != nil {
		return nil, err
	}
	if err := list("  ", "steps", len(f.Steps), func(i int) any { return f.Steps[i] }, false); err != nil {
		return nil, err
	}
	b.WriteString("  \"expect\": {\n")
	e := f.Expect
	if err := list("    ", "rooms", len(e.Rooms), func(i int) any { return e.Rooms[i] }, false); err != nil {
		return nil, err
	}
	if err := list("    ", "edges", len(e.Edges), func(i int) any { return e.Edges[i] }, false); err != nil {
		return nil, err
	}
	if err := list("    ", "steps", len(e.Steps), func(i int) any { return e.Steps[i] }, true); err != nil {
		return nil, err
	}
	b.WriteString("  }\n}\n")
	var check Fixture
	if err := json.Unmarshal([]byte(b.String()), &check); err != nil {
		return nil, fmt.Errorf("fixture writer produced invalid JSON: %w", err)
	}
	return []byte(b.String()), nil
}
