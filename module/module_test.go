package module

import (
	"strings"
	"testing"
)

type m struct {
	name  string
	needs []string
}

func (m m) Name() string        { return m.name }
func (m m) DependsOn() []string { return m.needs }

func TestOrder(t *testing.T) {
	r, err := NewRegistry(m{"c", []string{"b"}}, m{"a", nil}, m{"b", []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range r.All() {
		names = append(names, x.Name())
	}
	if got := strings.Join(names, ""); got != "abc" {
		t.Error(got)
	}
	for want, list := range map[string][]Module{
		"a -> b -> a":    {m{"a", []string{"b"}}, m{"b", []string{"a"}}},
		"not registered": {m{"a", []string{"x"}}},
		"twice":          {m{"a", nil}, m{"a", nil}},
	} {
		if _, err := NewRegistry(list...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}
