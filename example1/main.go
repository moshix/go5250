// Command example1 shows TN5250 connection handling with go5250:
//
//   - a listener with a goroutine per connection;
//   - NegotiateTelnet bounded by an overall deadline, and what to do with
//     clients that aren't 5250 displays (ErrNo5250, ErrUnknownTerminal);
//   - a screen showing what was negotiated: terminal type, screen size,
//     colour and DBCS support, device name, code page and the NEW-ENVIRON
//     variables. AltScreen gives a 27x132 model (IBM-3477-FC) its wide
//     screen and the layout adapts to the width;
//   - an idle timeout with SetReadDeadline: first a "still there?" notice
//     and the alarm, then a disconnect;
//   - the Message Waiting light, the alarm and Write Error Code
//     (WriteErrorLine) on the operator's request;
//   - a clean shutdown on Ctrl-C: the listener is closed, every session
//     gets a goodbye screen and ends, and each connection is closed and
//     forgotten.
//
// Run it with
//
//	go run ./example1 -port 2300
//
// and connect a TN5250 client ("tn5250 localhost:2300"). Try a wide
// terminal type too, e.g. "tn5250 +term=IBM-3477-FC localhost:2300"
// (the option name depends on the client).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/moshix/go5250"
)

func main() {
	port := flag.Int("port", 2300, "TCP port to listen on")
	idle := flag.Duration("idle", 5*time.Minute,
		"idle time before the \"still there?\" notice")
	grace := flag.Duration("grace", 30*time.Second,
		"time after the notice before disconnecting")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt,
		syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s; Ctrl-C to stop", ln.Addr())

	srv := newServer(ctx, *idle, *grace, log.Default())
	// Closing the listener is what makes Accept return, so do it as soon
	// as the signal arrives.
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	srv.acceptLoop(ln)

	log.Print("shutting down, waiting for sessions to end")
	if !srv.shutdown(5 * time.Second) {
		log.Print("some sessions did not end in time")
	}
}

// server holds the settings and the set of live connections.
type server struct {
	ctx       context.Context
	cancel    context.CancelFunc
	idle      time.Duration
	grace     time.Duration
	negotiate time.Duration // overall limit for NegotiateTelnet
	log       *log.Logger

	wg sync.WaitGroup
	mu sync.Mutex
	// conns holds every live connection. The value is true while the
	// connection is still in NegotiateTelnet, which shutdown can only
	// interrupt by closing it.
	conns map[net.Conn]bool
}

func newServer(parent context.Context, idle, grace time.Duration,
	logger *log.Logger) *server {

	ctx, cancel := context.WithCancel(parent)
	return &server{ctx: ctx, cancel: cancel, idle: idle, grace: grace,
		negotiate: 20 * time.Second, log: logger,
		conns: make(map[net.Conn]bool)}
}

// acceptLoop accepts connections until the listener is closed.
func (s *server) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.log.Printf("accept: %v", err)
			}
			return
		}
		s.start(conn)
	}
}

// start runs handle for conn in its own goroutine and keeps track of it.
func (s *server) start(conn net.Conn) {
	s.mu.Lock()
	s.conns[conn] = true // negotiation is the first thing handle does
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.conns, conn)
			s.mu.Unlock()
		}()
		s.handle(conn)
	}()
}

// shutdown ends every session and waits up to timeout for them. It
// reports whether they all ended.
//
// A session spends its life blocked reading from the terminal, so
// cancelling the context alone wouldn't reach it. Setting a read deadline
// in the past wakes the read with a timeout; the session then sees the
// cancelled context and says goodbye. The order matters: the session sets
// its own deadline before it checks the context, and we cancel before we
// set ours, so whichever happens last, the session notices.
//
// A connection still in NegotiateTelnet is different: the library sets a
// fresh read deadline for every wait, which would undo ours, and there is
// no screen to say goodbye on yet. Those are simply closed, which ends
// the negotiation with an error.
func (s *server) shutdown(timeout time.Duration) bool {
	s.cancel()
	s.mu.Lock()
	for conn, negotiating := range s.conns {
		if negotiating {
			conn.Close()
		} else {
			conn.SetReadDeadline(time.Unix(1, 0))
		}
	}
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// handle runs one connection.
func (s *server) handle(conn net.Conn) {
	who := conn.RemoteAddr().String()
	defer conn.Close()
	// Forget drops the library's per-connection state. The library does
	// it by itself when a read sees the connection closed by the client,
	// but not when we are the ones hanging up.
	defer go5250.Forget(conn)

	dev, err := s.negotiateTelnet(conn)
	switch {
	case errors.Is(err, go5250.ErrNo5250):
		// Typically a plain telnet client. Tell it in ASCII, since it
		// won't understand a 5250 data stream.
		s.log.Printf("%s: not a TN5250 client: %v", who, err)
		conn.Write([]byte("This port only accepts TN5250 display " +
			"sessions.\r\n"))
		return
	case errors.Is(err, go5250.ErrUnknownTerminal):
		// The client negotiated TN5250 but its terminal type isn't one
		// of the 5250 display families (5251, 5291, 5292, 3179, 3180,
		// 3196, 3197, 3476, 3477, 3486, 3487, 3488, 5555): typically a
		// 5250 printer session. It has no screen for us.
		s.log.Printf("%s: rejected: %v", who, err)
		return
	case err != nil:
		s.log.Printf("%s: negotiation failed: %v", who, err)
		return
	}

	// From here on shutdown reaches the session through the read
	// deadline. Switch over under the lock and look at the context in the
	// same breath: a shutdown that came first has closed the connection
	// already, one that comes later sees the flag.
	s.mu.Lock()
	s.conns[conn] = false
	stopping := s.ctx.Err() != nil
	s.mu.Unlock()
	if stopping {
		return
	}
	s.log.Printf("%s: %s connected", who, dev.TerminalType())

	if err := s.session(conn, dev); err != nil {
		s.log.Printf("%s: %v", who, err)
	}
	s.log.Printf("%s: disconnected", who)
}

// negotiateTelnet is NegotiateTelnet with an overall deadline. The library
// already bounds each wait for the client, but a client that answers just
// slowly enough could still drag it out, and the library manages the read
// deadline itself. Closing the connection when the time is up is the one
// thing that always works.
func (s *server) negotiateTelnet(conn net.Conn) (go5250.DevInfo, error) {
	timer := time.AfterFunc(s.negotiate, func() { conn.Close() })
	conn.SetWriteDeadline(time.Now().Add(s.negotiate))
	dev, err := go5250.NegotiateTelnet(conn)
	conn.SetWriteDeadline(time.Time{})
	if !timer.Stop() {
		return nil, fmt.Errorf("negotiation took longer than %s",
			s.negotiate)
	}
	return dev, err
}
