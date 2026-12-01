package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moshix/go5250"
	"github.com/moshix/go5250/internal/fake5250"
	"github.com/moshix/go5250/internal/screentest"
)

// logBuffer collects log output; tests read it while sessions write.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func testServer(idle, grace time.Duration) (*server, *logBuffer) {
	lb := &logBuffer{}
	return newServer(context.Background(), idle, grace,
		log.New(lb, "", 0)), lb
}

// connectTerm starts a session for a fake terminal.
func connectTerm(t *testing.T, s *server,
	opt fake5250.Options) *fake5250.Terminal {

	t.Helper()
	conn, term := screentest.NewTerminal(t, opt)
	s.start(conn)
	return term
}

// waitClosed waits until the server hung up on term.
func waitClosed(t *testing.T, term *fake5250.Terminal) {
	t.Helper()
	if !term.Wait(screentest.WaitTime, func() bool { return term.Err() != nil }) {
		t.Fatal("the server did not close the connection")
	}
}

func TestScreensFit(t *testing.T) {
	long := screentest.Long(300)
	var many []envVar
	for i := 0; i < 60; i++ {
		many = append(many, envVar{Name: screentest.Long(20), Value: long})
	}
	for _, size := range [][2]int{{24, 80}, {27, 132}} {
		rows, cols := size[0], size[1]
		// Capacity of the variable area, to hit the "... and N more"
		// boundary exactly.
		capacity := (rows - 3 - envFirstRow) * max((cols-1)/65, 1)
		if cols == 80 {
			capacity = rows - 3 - envFirstRow
		}
		for _, n := range []int{0, 1, capacity, capacity + 1, len(many)} {
			v := &view{Rows: rows, Cols: cols, TermType: long,
				Color: true, DBCS: true, DevName: long, Codepage: long,
				Env: many[:n], Idle: long, Light: true, Status: long}
			name := fmt.Sprintf("%dx%d, %d variables", rows, cols, n)
			screentest.Check(t, name, infoScreen(v), nil, rows, cols)
			screentest.Check(t, name+" (status)", statusScreen(v, long), nil, rows,
				cols)
		}
	}
	screentest.Check(t, "bye", byeScreen(nil, long), nil, 24, 80)
}

func TestPrintable(t *testing.T) {
	if got := printable("\x01\xab"); got != "x'01AB'" {
		t.Errorf("binary: %q", got)
	}
	if got := printable("\x05"); got != "x'05'" {
		t.Errorf("binary: %q", got)
	}
	if got := printable("QPADEV0001"); got != "QPADEV0001" {
		t.Errorf("text: %q", got)
	}
}

// TestWideTerminal connects a 27x132 colour terminal with environment
// variables and uses the message light, the alarm and Write Error Code.
func TestWideTerminal(t *testing.T) {
	s, _ := testServer(time.Minute, time.Minute)
	term := connectTerm(t, s, fake5250.Options{
		TermType: "IBM-3477-FC",
		Env: []fake5250.EnvVar{
			{Name: "USER", Value: "ALICE"},
			{Name: "DEVNAME", Value: "QPADEV0001", UserVar: true},
			{Name: "CODEPAGE", Value: "273"},
			{Name: "KBDTYPE", Value: "AGB"},
			// Binary, but without the NEW-ENVIRON tag bytes 00-03, which the
			// fake terminal doesn't escape.
			{Name: "IBMRSEED", Value: "\x10\x80\xfe", UserVar: true},
			{Name: "IBMSUBSPW", Value: "secret", UserVar: true},
		},
		Codec: go5250.Codepage273().(fake5250.Codec),
	})
	screentest.WaitText(t, term, "TN5250 connection")
	screentest.WaitReady(t, term)
	if r, c := term.Size(); r != 27 || c != 132 {
		t.Fatalf("screen %dx%d, want 27x132", r, c)
	}
	for _, text := range []string{"IBM-3477-FC", "27 x 132 (wide model",
		"QPADEV0001", "Code page", "273", "x'1080FE'",
		"(6 bytes, not shown)", "NEW-ENVIRON variables (6)"} {
		screentest.WaitText(t, term, text)
	}
	if screentest.FindRow(term, "secret") >= 0 {
		t.Error("IBMSUBSPW shown")
	}
	screentest.CheckTerminal(t, term)

	screentest.Press(t, term, go5250.AIDPF5)
	screentest.WaitText(t, term, "Message light on.")
	if !term.MessageLight() {
		t.Error("message light is off")
	}
	screentest.WaitReady(t, term)
	screentest.Press(t, term, go5250.AIDPF6)
	screentest.WaitText(t, term, "Alarm sounded.")
	if term.Alarms() == 0 {
		t.Error("no alarm")
	}

	// F7: the screen comes back with the error line on top, keyboard
	// locked until Reset, read still pending.
	screentest.WaitReady(t, term)
	screentest.Press(t, term, go5250.AIDPF7)
	errorLine := func(want string) {
		t.Helper()
		ok := term.Wait(screentest.WaitTime, func() bool {
			line, inErr := term.ErrorLine()
			return inErr && strings.Contains(
				go5250.Codepage273().Decode(line), want)
		})
		if !ok {
			line, _ := term.ErrorLine()
			t.Fatalf("error line %q, want %q",
				go5250.Codepage273().Decode(line), want)
		}
	}
	errorLine("This is Write Error Code.")
	if term.ReadPending() == 0 {
		t.Fatal("read not pending under the error line")
	}

	// Help in the error state is answered with another error line.
	if err := term.Help(); err != nil {
		t.Fatal(err)
	}
	errorLine("Help for code 0000")
	term.Reset()
	screentest.WaitReady(t, term)

	screentest.Press(t, term, go5250.AIDPF3)
	screentest.WaitText(t, term, "Goodbye.")
	waitClosed(t, term)
	if term.MessageLight() {
		t.Error("message light left on")
	}
}

// TestIdle lets the session time out once, answers the notice, then lets
// it time out for good.
func TestIdle(t *testing.T) {
	s, _ := testServer(150*time.Millisecond, 150*time.Millisecond)
	term := connectTerm(t, s, fake5250.Options{})
	screentest.WaitText(t, term, "TN5250 connection")
	screentest.WaitText(t, term, "Still there?")
	// The notice was a partial update: the read is still pending.
	screentest.WaitReady(t, term)
	screentest.CheckTerminal(t, term)
	alarms := term.Alarms()
	if alarms == 0 {
		t.Error("no alarm with the notice")
	}

	screentest.Press(t, term, go5250.AIDEnter)
	if !term.Wait(screentest.WaitTime, func() bool {
		return screentest.FindRow(term, "Still there?") < 0 &&
			screentest.FindRow(term, "TN5250 connection") >= 0
	}) {
		t.Fatalf("notice not cleared:\n%s", screentest.Dump(term))
	}

	screentest.WaitText(t, term, "Still there?")
	screentest.WaitText(t, term, "Disconnected after")
	waitClosed(t, term)
}

func TestRejectNonDisplay(t *testing.T) {
	s, lb := testServer(time.Minute, time.Minute)
	term := connectTerm(t, s, fake5250.Options{TermType: "IBM-3812-1"})
	waitClosed(t, term)
	if !s.shutdown(screentest.WaitTime) {
		t.Fatal("handler still running")
	}
	if !strings.Contains(lb.String(), "rejected: unknown terminal type") {
		t.Errorf("log: %q", lb.String())
	}
}

// TestShutdownDuringNegotiation: a client that connects and then says
// nothing is still inside NegotiateTelnet when Ctrl-C comes. Shutdown must
// not wait for the negotiation timeout.
func TestShutdownDuringNegotiation(t *testing.T) {
	s, lb := testServer(time.Minute, time.Minute)
	s.negotiate = time.Minute
	server, client := net.Pipe()
	defer client.Close()
	go func() { // drain what the server sends, answer nothing
		buf := make([]byte, 64)
		for {
			if _, err := client.Read(buf); err != nil {
				return
			}
		}
	}()
	s.start(server)
	time.Sleep(50 * time.Millisecond) // let it get into the negotiation

	start := time.Now()
	if !s.shutdown(time.Second) {
		t.Fatal("shutdown waited for the negotiation")
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("shutdown took %s", d)
	}
	if !strings.Contains(lb.String(), "negotiation failed") {
		t.Errorf("log: %q", lb.String())
	}
}

func TestNegotiationDeadline(t *testing.T) {
	s, lb := testServer(time.Minute, time.Minute)
	s.negotiate = 100 * time.Millisecond
	// A client that never says anything.
	server, client := net.Pipe()
	defer client.Close()
	go func() { // drain what the server sends
		buf := make([]byte, 64)
		for {
			if _, err := client.Read(buf); err != nil {
				return
			}
		}
	}()
	s.start(server)
	if !s.shutdown(screentest.WaitTime) {
		t.Fatal("handler still running")
	}
	if !strings.Contains(lb.String(), "negotiation") {
		t.Errorf("log: %q", lb.String())
	}
}

// TestShutdown ends two waiting sessions the way Ctrl-C does, and checks
// that the accept loop stops when the listener closes.
func TestShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := testServer(time.Minute, time.Minute)
	loopDone := make(chan struct{})
	go func() {
		s.acceptLoop(ln)
		close(loopDone)
	}()

	a := connectTerm(t, s, fake5250.Options{})
	b := connectTerm(t, s, fake5250.Options{TermType: "IBM-3477-FC"})
	for _, term := range []*fake5250.Terminal{a, b} {
		screentest.WaitText(t, term, "TN5250 connection")
		screentest.WaitReady(t, term)
	}

	ln.Close()
	select {
	case <-loopDone:
	case <-time.After(screentest.WaitTime):
		t.Fatal("accept loop still running")
	}
	if !s.shutdown(screentest.WaitTime) {
		t.Fatal("sessions did not end")
	}
	for _, term := range []*fake5250.Terminal{a, b} {
		screentest.WaitText(t, term, "The server is shutting down.")
		waitClosed(t, term)
	}
}
