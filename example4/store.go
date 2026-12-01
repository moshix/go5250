package main

import (
	"sort"
	"sync"
)

// user is a sign-on account.
type user struct {
	ID       string
	Password string // plain text: this is a demo, not a security example
	Name     string
}

// order is one saved order.
type order struct {
	Number   int
	User     string
	Customer string
	Item     string
	Quantity int
	Note     string
}

// catalog lists the item codes an order may use.
var catalog = map[string]string{
	"A100": "Widget, small",
	"B200": "Widget, large",
	"C300": "Gadget",
}

// store is an in-memory database shared by all sessions.
type store struct {
	mu     sync.Mutex
	users  map[string]user
	orders []order
	next   int
}

func newStore() *store {
	return &store{
		users: map[string]user{
			"DEMO": {ID: "DEMO", Password: "5250", Name: "Demo User"},
		},
		next: 1001,
	}
}

// signOn returns the user if the password matches.
func (s *store) signOn(id, password string) (user, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok || u.Password != password {
		return user{}, false
	}
	return u, true
}

// addOrder saves o and returns it with its order number.
func (s *store) addOrder(o order) order {
	s.mu.Lock()
	defer s.mu.Unlock()
	o.Number = s.next
	s.next++
	s.orders = append(s.orders, o)
	return o
}

// ordersFor returns the orders of one user, newest first.
func (s *store) ordersFor(id string) []order {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []order
	for _, o := range s.orders {
		if o.User == id {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number > out[j].Number })
	return out
}
