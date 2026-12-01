package go5250

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

// countingLock is a sync.Locker that counts Lock and Unlock calls and
// reports an Unlock of a lock that isn't held instead of crashing the
// test binary the way sync.Mutex does.
type countingLock struct {
	t        testing.TB
	mu       sync.Mutex
	held     atomic.Bool
	locks    atomic.Int32
	unlocks  atomic.Int32
	onUnlock func() // runs inside Unlock, before the lock is released
}

func (l *countingLock) Lock() {
	l.mu.Lock()
	l.held.Store(true)
	l.locks.Add(1)
}

func (l *countingLock) Unlock() {
	if !l.held.CompareAndSwap(true, false) {
		l.t.Errorf("Unlock of a lock that isn't held")
		return
	}
	if l.onUnlock != nil {
		l.onUnlock()
	}
	l.unlocks.Add(1)
	l.mu.Unlock()
}

// newHeldLock returns a countingLock the caller already holds, the way
// ShowScreenOpts expects SendLock.
func newHeldLock(t testing.TB) *countingLock {
	l := &countingLock{t: t}
	l.Lock()
	l.locks.Store(0) // count only the library's own Lock calls
	return l
}

// waitFree waits until the lock can be taken, then leaves it free again.
func waitFree(l *countingLock) bool {
	for end := time.Now().Add(waitTime); time.Now().Before(end); {
		if l.mu.TryLock() {
			l.mu.Unlock()
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// checkReleased verifies the lock was unlocked wantUnlocks times (once per
// library Lock call, plus once for the caller's initial hold) and is free
// now.
func (l *countingLock) checkReleased(t *testing.T, what string,
	wantUnlocks int32) {

	t.Helper()
	if n := l.unlocks.Load(); n != wantUnlocks {
		t.Errorf("%s: %d unlocks, want %d", what, n, wantUnlocks)
	}
	if l.held.Load() {
		t.Errorf("%s: lock still held", what)
	}
	if !l.mu.TryLock() {
		t.Errorf("%s: lock not free", what)
		return
	}
	l.mu.Unlock()
}

// The lock is released once the screen is on the wire and the read is
// noted as pending, before PostSendCallback, and not held while waiting.
func TestSendLockReleasedAfterSend(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	l := newHeldLock(t)
	var order []string
	l.onUnlock = func() {
		// The record has been written completely: the terminal gets to
		// process it without any help from the sender.
		sent := term.Wait(waitTime, func() bool {
			return term.Records() == 1
		})
		if !sent {
			t.Error("Unlock before the screen was sent")
		}
		if !readIsPending(conn) {
			t.Error("Unlock before the pending read was noted")
		}
		order = append(order, "unlock")
	}
	s := Screen{{Row: 0, Col: 0, Write: true, Name: "a", Length: 5}}
	ch := showAsync(conn, s, nil, ScreenOpts{SendLock: l,
		PostSendCallback: func(any) error {
			order = append(order, "callback")
			return nil
		}})
	waitInput(t, term)

	// While ShowScreenOpts waits for the key, others can take the lock.
	// (Through the mutex itself, so the counters stay the library's.)
	got := make(chan struct{})
	go func() {
		l.mu.Lock()
		l.mu.Unlock()
		close(got)
	}()
	select {
	case <-got:
	case <-time.After(waitTime):
		t.Fatal("lock held while waiting for the operator")
	}

	term.TypeAt(0, 1, "x")
	term.PressAID(byte(AIDEnter))
	if r := waitResult(t, ch); r.Values["a"] != "x" {
		t.Errorf("%+v", r)
	}
	l.checkReleased(t, "with response", 1)
	if l.locks.Load() != 0 {
		t.Errorf("ShowScreenOpts called Lock")
	}
	if strings.Join(order, ",") != "unlock,callback" {
		t.Errorf("order %v", order)
	}
}

// Every way out of ShowScreenOpts releases the lock exactly once.
func TestSendLockAllPaths(t *testing.T) {
	ok := Screen{{Row: 0, Col: 0, Content: "x"}}
	boom := errors.New("boom")

	t.Run("NoResponse", func(t *testing.T) {
		conn, term, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		if _, err := ShowScreenOpts(ok, nil, conn, ScreenOpts{SendLock: l,
			NoResponse: true}); err != nil {
			t.Fatal(err)
		}
		term.Wait(waitTime, func() bool { return term.Records() == 1 })
		l.checkReleased(t, "NoResponse", 1)
	})

	t.Run("NoClear update", func(t *testing.T) {
		conn, _, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		_, err := ShowScreenOpts(ok, nil, conn, ScreenOpts{SendLock: l,
			NoClear: true, NoResponse: true, MoveCursor: true})
		if err != nil {
			t.Fatal(err)
		}
		l.checkReleased(t, "NoClear", 1)
	})

	t.Run("callback error", func(t *testing.T) {
		conn, _, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		_, err := ShowScreenOpts(ok, nil, conn, ScreenOpts{SendLock: l,
			PostSendCallback: func(any) error {
				if l.unlocks.Load() != 1 {
					t.Error("callback ran with the lock held")
				}
				return boom
			}})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		l.checkReleased(t, "callback error", 1)
	})

	t.Run("layout error", func(t *testing.T) {
		conn, term, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		bad := Screen{
			{Row: 0, Col: 0, Write: true, Name: "a", Length: 10},
			{Row: 0, Col: 5, Write: true, Name: "b"},
		}
		if _, err := ShowScreenOpts(bad, nil, conn,
			ScreenOpts{SendLock: l}); err == nil {
			t.Fatal("no error")
		}
		l.checkReleased(t, "layout error", 1)
		time.Sleep(20 * time.Millisecond)
		if term.Records() != 0 {
			t.Error("something was sent")
		}
	})

	t.Run("NoDataKeys error", func(t *testing.T) {
		conn, _, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		if _, err := ShowScreenOpts(ok, nil, conn, ScreenOpts{SendLock: l,
			NoDataKeys: []AID{AIDEnter}}); err == nil {
			t.Fatal("no error")
		}
		l.checkReleased(t, "NoDataKeys error", 1)
	})

	t.Run("write error", func(t *testing.T) {
		server, _ := pipe(t)
		l := newHeldLock(t)
		_, err := ShowScreenOpts(ok, nil, failConn{server},
			ScreenOpts{SendLock: l, PostSendCallback: func(any) error {
				t.Error("callback after a failed write")
				return nil
			}})
		if !errors.Is(err, errBroken) {
			t.Fatal(err)
		}
		l.checkReleased(t, "write error", 1)
	})

	t.Run("read error", func(t *testing.T) {
		conn, term, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		ch := showAsync(conn, ok, nil, ScreenOpts{SendLock: l})
		waitInput(t, term)
		term.Close()
		select {
		case r := <-ch:
			if r.err == nil {
				t.Fatal("no error")
			}
		case <-time.After(waitTime):
			t.Fatal("no error")
		}
		l.checkReleased(t, "read error", 1)
	})

	t.Run("panic", func(t *testing.T) {
		conn, _, _ := startFake(t, fake5250.Options{})
		l := newHeldLock(t)
		func() {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			ShowScreenOpts(ok, nil, conn, ScreenOpts{SendLock: l,
				Codepage: panicPage{}})
		}()
		l.checkReleased(t, "panic", 1)
	})

	t.Run("nil lock", func(t *testing.T) {
		conn, _, _ := startFake(t, fake5250.Options{})
		if _, err := ShowScreenOpts(ok, nil, conn,
			ScreenOpts{NoResponse: true}); err != nil {
			t.Fatal(err)
		}
	})
}

// panicPage is a code page whose Encode panics.
type panicPage struct{ upperOnly }

func (panicPage) Encode(string) []byte { panic("encode") }

// HandleScreenOpts: the caller's hold covers the first draw, every redraw
// takes the lock again, and it is free when HandleScreenOpts returns.
func TestHandleScreenOptsSendLock(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 0, Content: "Qty"},
		{Row: 0, Col: 4, Write: true, Name: "qty", Length: 3},
		{Row: 21, Col: 0, Name: "err"},
	}
	l := newHeldLock(t)
	type result struct {
		r   Response
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := HandleScreenOpts(s, Rules{"qty": {Validator: IsInteger}},
			nil, []AID{AIDEnter}, nil, "err", conn,
			ScreenOpts{SendLock: l, CursorRow: 0, CursorCol: 5})
		done <- result{r, err}
	}()
	waitInput(t, term)
	// The terminal may have processed the screen a moment before the
	// library got round to the Unlock.
	if !waitFree(l) {
		t.Fatal("lock held while waiting")
	}

	// A failing rule and an unknown key: two redraws.
	term.TypeAt(0, 5, "abc")
	term.PressAID(byte(AIDEnter))
	term.Wait(waitTime, func() bool {
		return strings.Contains(term.Row(21), "not valid")
	})
	waitInput(t, term)
	term.PressAID(byte(AIDPF5))
	term.Wait(waitTime, func() bool {
		return strings.Contains(term.Row(21), "unknown key")
	})
	waitInput(t, term)
	term.SetCursor(0, 5)
	term.EraseEOF()
	term.Type("12")
	term.PressAID(byte(AIDEnter))
	r := <-done
	if r.err != nil || r.r.Values["qty"] != "12" {
		t.Fatalf("%+v %v", r.r, r.err)
	}
	if n := l.locks.Load(); n != 2 {
		t.Errorf("%d Lock calls, want 2 (one per redraw)", n)
	}
	l.checkReleased(t, "HandleScreenOpts", 3)
}

// A background goroutine paints NoClear updates under the same lock while
// the main goroutine shows screens with SendLock, for the race detector.
func TestSendLockWithPainter(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	var mu sync.Mutex
	s := Screen{
		{Row: 0, Col: 0, Write: true, Name: "a", Length: 5},
		{Row: 3, Col: 0, Name: "tick", Content: "start"},
	}
	stop := make(chan struct{})
	painted := make(chan struct{})
	go func() {
		defer close(painted)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			mu.Lock()
			_, err := ShowScreenOpts(Screen{{Row: 3, Col: 0,
				Content: fmt.Sprintf("tick %05d", i)}}, nil, conn,
				ScreenOpts{NoClear: true, NoResponse: true, SendLock: &mu})
			if err != nil {
				t.Error(err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	for round := 0; round < 5; round++ {
		mu.Lock()
		ch := showAsync(conn, s, nil, ScreenOpts{SendLock: &mu})
		waitInput(t, term)
		term.TypeAt(0, 1, fmt.Sprint(round))
		term.PressAID(byte(AIDEnter))
		if r := waitResult(t, ch); r.Values["a"] != fmt.Sprint(round) {
			t.Errorf("round %d: %+v", round, r)
		}
	}
	close(stop)
	<-painted
	checkScreen(t, term)
	if !mu.TryLock() {
		t.Error("lock left held")
	}
}
