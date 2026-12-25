// Package module keeps the modules of an application and puts them in an order
// in which every module comes after those that it needs.
package module

import (
	"fmt"
	"strings"
)

// Module is a part of an application. What else it does is up to the optional
// interfaces of package app.
type Module interface {
	// Name identifies the module; it also names its migrations.
	Name() string
}

// Dependent is a module that needs others.
type Dependent interface {
	DependsOn() []string
}

// Registry holds modules.
type Registry struct {
	list   []Module
	byName map[string]Module
}

// NewRegistry orders modules. Otherwise it keeps the given order.
func NewRegistry(modules ...Module) (*Registry, error) {
	r := &Registry{byName: map[string]Module{}}
	for _, m := range modules {
		if m.Name() == "" {
			return nil, fmt.Errorf("module %T has no name", m)
		}
		if r.byName[m.Name()] != nil {
			return nil, fmt.Errorf("module %q is registered twice", m.Name())
		}
		r.byName[m.Name()] = m
	}
	const visiting, done = 1, 2
	state := map[string]int{}
	var visit func(m Module, path []string) error
	visit = func(m Module, path []string) error {
		name := m.Name()
		path = append(path, name)
		switch state[name] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("modules need each other: %s", strings.Join(path, " -> "))
		}
		state[name] = visiting
		if d, ok := m.(Dependent); ok {
			for _, needed := range d.DependsOn() {
				if r.byName[needed] == nil {
					return fmt.Errorf("module %q needs the module %q, which is not registered", name, needed)
				}
				if err := visit(r.byName[needed], path); err != nil {
					return err
				}
			}
		}
		state[name] = done
		r.list = append(r.list, m)
		return nil
	}
	for _, m := range modules {
		if err := visit(m, nil); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// All returns the modules in order.
func (r *Registry) All() []Module { return r.list }

// Get returns a module by name, or nil.
func (r *Registry) Get(name string) Module { return r.byName[name] }
