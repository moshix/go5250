package main

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// message is one line of the chat log.
type message struct {
	When   time.Time
	From   string
	Text   string
	System bool // join/leave notices
}

// member is one session in the room.
type member struct {
	Nick string

	// wake has room for one signal. A post does a non-blocking send, so
	// a burst of messages turns into a single repaint and a slow
	// terminal never holds up the poster.
	wake chan struct{}
}

// maxLog is how many messages the room remembers.
const maxLog = 200

// room is the shared chat room: the message log and who is in it.
type room struct {
	mu      sync.Mutex
	log     []message
	members map[string]*member // by nickname
	now     func() time.Time
}

func newRoom() *room {
	return &room{members: make(map[string]*member), now: time.Now}
}

var errNickTaken = errors.New("nickname is in use")

// join adds a member and tells everyone else.
func (r *room) join(nick string) (*member, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.members[nick]; ok {
		return nil, errNickTaken
	}
	m := &member{Nick: nick, wake: make(chan struct{}, 1)}
	r.members[nick] = m
	r.appendLocked(message{From: nick, Text: nick + " joined",
		System: true}, m)
	return m, nil
}

// leave removes a member and tells everyone else.
func (r *room) leave(m *member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.members, m.Nick)
	r.appendLocked(message{From: m.Nick, Text: m.Nick + " left",
		System: true}, m)
}

// post adds a message from m. Every member except m is woken up; m
// redraws its whole screen right after posting anyway.
func (r *room) post(m *member, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendLocked(message{From: m.Nick, Text: text}, m)
}

func (r *room) appendLocked(msg message, from *member) {
	msg.When = r.now()
	r.log = append(r.log, msg)
	if len(r.log) > maxLog {
		r.log = append(r.log[:0:0], r.log[len(r.log)-maxLog:]...)
	}
	for _, other := range r.members {
		if other == from {
			continue
		}
		select {
		case other.wake <- struct{}{}:
		default: // a repaint is already pending, it will see this too
		}
	}
}

// view returns the last n messages and the sorted nicknames, a consistent
// snapshot for one paint.
func (r *room) view(n int) ([]message, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	start := max(len(r.log)-n, 0)
	msgs := append([]message(nil), r.log[start:]...)
	nicks := make([]string, 0, len(r.members))
	for nick := range r.members {
		nicks = append(nicks, nick)
	}
	sort.Strings(nicks)
	return msgs, nicks
}
