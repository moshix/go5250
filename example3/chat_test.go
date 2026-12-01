package main

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moshix/go5250"
	"github.com/moshix/go5250/internal/fake5250"
	"github.com/moshix/go5250/internal/screentest"
)

func TestScreensFit(t *testing.T) {
	long := screentest.Long(200)
	nick := screentest.Long(nickLen)

	for _, e := range []string{"", nickRules[fNick].ErrorText,
		"Record Backspace: unknown key",
		nick + " is already in the room, pick another."} {
		screentest.Check(t, "nick", nickScreen,
			map[string]string{fNick: long, fErr: e}, 24, 80)
	}

	// The longest message the input field allows, from the longest nick,
	// plus long system messages and a crowd of members.
	var msgs []message
	for i := 0; i < 50; i++ {
		msgs = append(msgs,
			message{From: nick, Text: screentest.Long(inputLen)},
			message{From: nick, Text: strings.Repeat("word ", 20)},
			message{From: nick, Text: nick + " joined", System: true})
	}
	var nicks []string
	for i := 0; i < 30; i++ {
		nicks = append(nicks, nick)
	}
	for _, n := range []int{0, 1, len(msgs)} {
		name := fmt.Sprintf("chat %d messages", n)
		screentest.Check(t, name, chatScreen(nil, msgs[:n], nicks, nick),
			map[string]string{fStatus: pad(nil, long, lineWidth),
				fInput: long}, 24, 80)
		screentest.Check(t, name+" (update)",
			messageArea(nil, msgs[:n], nicks, nick), nil, 24, 80)
	}
}

func TestWrap(t *testing.T) {
	for _, s := range []string{"", "short", screentest.Long(200),
		strings.Repeat("ab ", 70)} {
		for _, l := range wrap(nil, s, lineWidth) {
			if n := go5250.Cells(nil, l); n > lineWidth {
				t.Errorf("line of %d: %q", n, l)
			}
		}
	}
}

// client is one fake terminal connected to a running serve.
type client struct {
	term *fake5250.Terminal
	done chan error
}

func connect(t *testing.T, r *room, nick string) *client {
	t.Helper()
	conn, term := screentest.NewTerminal(t, fake5250.Options{})
	c := &client{term: term, done: make(chan error, 1)}
	go func(conn net.Conn) { c.done <- serve(conn, r) }(conn)
	screentest.WaitText(t, term, "Choose a nickname")
	screentest.WaitReady(t, term)
	screentest.TypeAt(t, term, 7, 26, nick)
	screentest.Press(t, term, go5250.AIDEnter)
	screentest.WaitText(t, term, "as "+nick)
	screentest.WaitReady(t, term)
	return c
}

func (c *client) quit(t *testing.T) {
	t.Helper()
	screentest.Press(t, c.term, go5250.AIDPF3)
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(screentest.WaitTime):
		t.Fatal("session did not end after F3")
	}
}

// TestLiveUpdate is the point of the example: A has half a line typed
// when B posts. A's message area shows B's message, while A's input, the
// cursor and the pending read are untouched. Then A finishes the line,
// presses Enter, and B sees it.
func TestLiveUpdate(t *testing.T) {
	r := newRoom()
	a := connect(t, r, "ALICE")
	b := connect(t, r, "BOB")

	// A sees B arrive without pressing anything.
	screentest.WaitText(t, a.term, "*** BOB joined")
	screentest.WaitText(t, a.term, "Here: ALICE BOB")

	// A starts typing but doesn't send.
	screentest.TypeAt(t, a.term, inputRow, inputCol+1, "half a li")
	r0, c0 := a.term.Cursor()
	records := a.term.Records()

	// B posts.
	screentest.TypeAt(t, b.term, inputRow, inputCol+1, "hello from bob")
	screentest.Press(t, b.term, go5250.AIDEnter)

	screentest.WaitText(t, a.term, "BOB: hello from bob")
	if a.term.Records() <= records {
		t.Fatal("A was not repainted")
	}
	screentest.RowHas(t, a.term, inputRow, "half a li")
	if r, c := a.term.Cursor(); r != r0 || c != c0 {
		t.Errorf("cursor moved from %d,%d to %d,%d", r0, c0, r, c)
	}
	if a.term.ReadPending() == 0 || a.term.KeyboardLocked() {
		t.Fatal("the repaint disturbed A's pending read or keyboard")
	}
	screentest.CheckTerminal(t, a.term)

	// A finishes the line and sends it with the same, still pending read.
	if err := a.term.Type("ne"); err != nil {
		t.Fatal(err)
	}
	screentest.Press(t, a.term, go5250.AIDEnter)
	screentest.WaitText(t, b.term, "ALICE: half a line")
	screentest.WaitText(t, a.term, "ALICE: half a line")
	screentest.WaitReady(t, a.term)
	if strings.Contains(a.term.Row(inputRow), "half a li") {
		t.Errorf("input not cleared after sending: %q",
			a.term.Row(inputRow))
	}
	screentest.CheckTerminal(t, b.term)

	// A leaves; B is told. A's terminal gets nothing after the session
	// ended, B still works.
	a.quit(t)
	screentest.WaitText(t, b.term, "*** ALICE left")
	screentest.WaitText(t, b.term, "Here: BOB ")
	b.quit(t)

	if _, nicks := r.view(0); len(nicks) != 0 {
		t.Errorf("still in the room: %v", nicks)
	}
}

func TestNickTaken(t *testing.T) {
	r := newRoom()
	a := connect(t, r, "ALICE")

	conn, term := screentest.NewTerminal(t, fake5250.Options{})
	done := make(chan error, 1)
	go func() { done <- serve(conn, r) }()
	screentest.WaitReady(t, term)
	screentest.TypeAt(t, term, 7, 26, "ALICE")
	screentest.Press(t, term, go5250.AIDEnter)
	screentest.WaitText(t, term, "ALICE is already in the room")
	screentest.WaitReady(t, term)
	screentest.Press(t, term, go5250.AIDPF3)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	a.quit(t)
}

// TestQuitWhileBusy ends sessions while others keep posting, to give the
// race detector a chance to see the repainter and the shutdown overlap.
func TestQuitWhileBusy(t *testing.T) {
	r := newRoom()
	a := connect(t, r, "A")
	b := connect(t, r, "B")
	poster, _ := r.join("BOT")
	stop := make(chan struct{})
	posted := make(chan struct{})
	go func() {
		defer close(posted)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			r.post(poster, fmt.Sprintf("tick %d", i))
			time.Sleep(time.Millisecond)
		}
	}()
	screentest.WaitText(t, a.term, "BOT: tick")
	a.quit(t)
	b.quit(t)
	close(stop)
	<-posted
	r.leave(poster)
}

// stallConn is the terminal's end of the pipe. While stalled, Read blocks,
// like a client that stopped reading: the server's writes then block too.
type stallConn struct {
	net.Conn
	mu      sync.Mutex
	stalled chan struct{} // non-nil while stalled; closed to resume
}

func (s *stallConn) stall() {
	s.mu.Lock()
	s.stalled = make(chan struct{})
	s.mu.Unlock()
}

func (s *stallConn) resume() {
	s.mu.Lock()
	if s.stalled != nil {
		close(s.stalled)
		s.stalled = nil
	}
	s.mu.Unlock()
}

func (s *stallConn) Read(b []byte) (int, error) {
	s.mu.Lock()
	ch := s.stalled
	s.mu.Unlock()
	if ch != nil {
		<-ch
	}
	return s.Conn.Read(b)
}

// TestStalledPeer: A stops reading. When B posts, A's repaint times out,
// A's session ends and leaves the room, and B carries on unaffected.
func TestStalledPeer(t *testing.T) {
	old := writeTimeout
	writeTimeout = 200 * time.Millisecond
	t.Cleanup(func() { writeTimeout = old })

	r := newRoom()
	server, client := net.Pipe()
	sc := &stallConn{Conn: client}
	aTerm := fake5250.New(sc, fake5250.Options{
		Codec: go5250.Codepage037().(fake5250.Codec)})
	t.Cleanup(func() {
		sc.resume()
		client.Close()
		server.Close()
	})
	aDone := make(chan error, 1)
	go func() { aDone <- serve(server, r) }()
	screentest.WaitReady(t, aTerm)
	screentest.TypeAt(t, aTerm, 7, 26, "A")
	screentest.Press(t, aTerm, go5250.AIDEnter)
	screentest.WaitText(t, aTerm, "as A")

	b := connect(t, r, "B")
	screentest.WaitText(t, aTerm, "*** B joined")

	sc.stall()
	// The fake terminal may already be inside a Read when the stall
	// starts, and that one still takes the next record, so B keeps posting
	// until A's repainter is really stuck and gives up.
	deadline := time.After(screentest.WaitTime)
	for i := 0; ; i++ {
		screentest.WaitReady(t, b.term)
		screentest.TypeAt(t, b.term, inputRow, inputCol+1,
			fmt.Sprintf("anyone there? %d", i))
		screentest.Press(t, b.term, go5250.AIDEnter)
		select {
		case err := <-aDone:
			if err == nil {
				t.Error("A's session ended without an error")
			}
		case <-time.After(writeTimeout / 2):
			continue
		case <-deadline:
			t.Fatal("A's session is still running")
		}
		break
	}
	screentest.WaitText(t, b.term, "*** A left")
	if _, nicks := r.view(0); len(nicks) != 1 || nicks[0] != "B" {
		t.Errorf("room: %v", nicks)
	}

	// B still works.
	screentest.WaitReady(t, b.term)
	screentest.TypeAt(t, b.term, inputRow, inputCol+1, "still here")
	screentest.Press(t, b.term, go5250.AIDEnter)
	screentest.WaitText(t, b.term, "B: still here")
	b.quit(t)
}

// TestShowReleasesPaintMu: show hands paintMu to ShowScreenOpts as its
// SendLock, which must release it on a failed send too, or every later
// repaint would hang.
func TestShowReleasesPaintMu(t *testing.T) {
	server, client := net.Pipe()
	client.Close()
	defer server.Close()
	r := newRoom()
	m, err := r.join("ALICE")
	if err != nil {
		t.Fatal(err)
	}
	c := &chatter{conn: server, room: r, me: m}
	if _, err := c.show(""); err == nil {
		t.Fatal("show on a closed connection succeeded")
	}
	if !c.paintMu.TryLock() {
		t.Fatal("paintMu still held after a failed show")
	}
	c.paintMu.Unlock()
}
