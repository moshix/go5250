// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Telnet options used by TN5250.
const (
	optBinary     = 0x00
	optTermType   = 0x18
	optEOR        = 0x19
	optNewEnviron = 0x27
)

// Subnegotiation bytes (RFC 1091 TERMINAL-TYPE, RFC 1572 NEW-ENVIRON).
const (
	sbIS      = 0x00
	sbSEND    = 0x01
	sbINFO    = 0x02
	envVAR    = 0x00
	envVALUE  = 0x01
	envESC    = 0x02
	envUSRVAR = 0x03
)

// ErrNo5250 indicates that the client did not negotiate the telnet options
// a TN5250 session needs (TERMINAL-TYPE, EOR and BINARY in both directions).
var ErrNo5250 = errors.New("couldn't negotiate telnet options for tn5250")

// ErrTelnetError indicates an unexpected response in the telnet protocol or
// a malformed 5250 record.
var ErrTelnetError = errors.New("telnet or 5250 protocol error")

// ErrUnknownTerminal indicates the client reported a terminal type that is
// not one of the 5250 display station families (5251, 5291, 5292, 3179,
// 3180, 3196, 3197, 3476, 3477, 3486, 3487, 3488, 5555), for example a
// 5250 printer. The error returned is an *UnknownTerminalError naming the
// type.
var ErrUnknownTerminal = errors.New("unknown terminal type")

// Negotiation timeouts. Each wait for a client answer is bounded so a
// client that never answers doesn't hold the goroutine forever. Variables
// so tests can shorten them.
var (
	negotiateTimeout = 10 * time.Second
	environTimeout   = 1500 * time.Millisecond
)

// Per-option negotiation state.
type optState uint8

const (
	optOff optState = iota
	optRequested
	optOn
	optRefused
)

// negotiator runs the server side of the telnet option dance. It tracks
// both directions of every option separately: "him" is what the client
// does (it said WILL), "us" is what we do (it said DO). An answer to a
// request we made is never acknowledged; only unsolicited requests get a
// reply. That keeps us out of loops with clients that answer every DO and
// WILL they see, including the acknowledgements of their own requests.
type negotiator struct {
	conn net.Conn
	st   *connState
	him  [256]optState
	us   [256]optState

	ttype    string
	gotTType bool
	env      map[string]string
	gotEnv   bool
}

// NegotiateTelnet negotiates the telnet options for a TN5250 session on a
// new connection and returns what it learned about the terminal. The
// sequence follows RFC 2877: DO NEW-ENVIRON and DO TERMINAL-TYPE, then
// NEW-ENVIRON SEND (all VAR and USERVAR variables), TERMINAL-TYPE SEND, and
// finally EOR and BINARY in both directions. A client that refuses
// NEW-ENVIRON is fine; one that refuses anything else gets ErrNo5250.
// Printers and non-5250 terminal types get ErrUnknownTerminal.
//
// Every wait for the client is bounded by a timeout. The connection's read
// deadline is cleared when NegotiateTelnet returns. On error the library's
// state for conn is dropped again (see Forget).
func NegotiateTelnet(conn net.Conn) (DevInfo, error) {
	dev, err := negotiate(conn)
	if err != nil {
		Forget(conn)
		return nil, err
	}
	return dev, nil
}

func negotiate(conn net.Conn) (DevInfo, error) {
	n := &negotiator{conn: conn, st: stateFor(conn),
		env: make(map[string]string)}
	defer conn.SetReadDeadline(time.Time{})

	n.him[optNewEnviron] = optRequested
	n.him[optTermType] = optRequested
	if err := writeRaw(conn, []byte{tnIAC, tnDO, optNewEnviron,
		tnIAC, tnDO, optTermType}); err != nil {
		return nil, err
	}
	// TERMINAL-TYPE is mandatory and gets the long timeout. Some clients
	// never answer DO NEW-ENVIRON at all, so that answer only gets a short
	// extra wait and silence counts as a refusal.
	err := n.waitFor(func() bool {
		return n.him[optTermType] != optRequested
	}, negotiateTimeout)
	if err != nil {
		return nil, err
	}
	if n.him[optTermType] != optOn {
		return nil, ErrNo5250
	}
	if n.him[optNewEnviron] == optRequested {
		err := n.waitFor(func() bool {
			return n.him[optNewEnviron] != optRequested
		}, environTimeout)
		if errors.Is(err, ErrNo5250) {
			debug("no answer to DO NEW-ENVIRON, continuing without it")
		} else if err != nil {
			return nil, err
		}
	}

	// NEW-ENVIRON is optional: ask for every VAR and USERVAR, but carry on
	// without them if the client is slow or silent.
	if n.him[optNewEnviron] == optOn {
		if err := writeRaw(conn, []byte{tnIAC, tnSB, optNewEnviron, sbSEND,
			envVAR, envUSRVAR, tnIAC, tnSE}); err != nil {
			return nil, err
		}
		err := n.waitFor(func() bool { return n.gotEnv }, environTimeout)
		if errors.Is(err, ErrNo5250) {
			debug("no NEW-ENVIRON reply, continuing without it")
		} else if err != nil {
			return nil, err
		}
	}

	if err := writeRaw(conn, []byte{tnIAC, tnSB, optTermType, sbSEND,
		tnIAC, tnSE}); err != nil {
		return nil, err
	}
	if err := n.waitFor(func() bool { return n.gotTType },
		negotiateTimeout); err != nil {
		return nil, err
	}
	termtype := strings.ToUpper(strings.TrimSpace(n.ttype))
	debug("terminal type " + termtype)
	if _, err := lookupTerminal(termtype); err != nil {
		return nil, err
	}

	// EOR and BINARY, both directions. The client may already have asked
	// for some of these on its own, in which case they are already on.
	var req []byte
	for _, opt := range []byte{optEOR, optBinary} {
		if n.him[opt] != optOn {
			n.him[opt] = optRequested
			req = append(req, tnIAC, tnDO, opt)
		}
		if n.us[opt] != optOn {
			n.us[opt] = optRequested
			req = append(req, tnIAC, tnWILL, opt)
		}
	}
	if len(req) > 0 {
		if err := writeRaw(conn, req); err != nil {
			return nil, err
		}
	}
	err = n.waitFor(func() bool {
		for _, opt := range []byte{optEOR, optBinary} {
			if n.him[opt] == optRequested || n.us[opt] == optRequested {
				return false
			}
		}
		return true
	}, negotiateTimeout)
	if err != nil {
		return nil, err
	}
	for _, opt := range []byte{optEOR, optBinary} {
		if n.him[opt] != optOn || n.us[opt] != optOn {
			return nil, ErrNo5250
		}
	}

	return makeDeviceInfo(termtype, n.env)
}

// waitFor processes telnet events until done() is true or the timeout
// expires. A timeout is reported as ErrNo5250.
func (n *negotiator) waitFor(done func() bool, timeout time.Duration) error {
	if err := n.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	for !done() {
		ev, err := n.next()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return ErrNo5250
			}
			return err
		}
		if err := n.handle(ev); err != nil {
			return err
		}
	}
	return nil
}

// next returns the next negotiation event. Data bytes can't legitimately
// arrive before EOR mode is on, so anything that isn't a telnet command is
// dropped.
func (n *negotiator) next() (tnEvent, error) {
	st := n.st
	st.rmu.Lock()
	defer st.rmu.Unlock()
	for {
		for st.pos < len(st.raw) {
			c := st.raw[st.pos]
			st.pos++
			ev, ok := st.step(c)
			if !ok {
				continue
			}
			if ev.kind == evVerb || ev.kind == evSB {
				return ev, nil
			}
			if ev.kind == evData && tracing() {
				debug(fmt.Sprintf("dropping data byte %02x during "+
					"negotiation", ev.b))
			}
		}
		cnt, err := st.fill(n.conn)
		if err != nil && cnt == 0 {
			if connGone(err) {
				Forget(n.conn)
			}
			return tnEvent{}, err
		}
	}
}

// acceptHim lists the options we let the client enable on its side.
func acceptHim(opt byte) bool {
	switch opt {
	case optBinary, optTermType, optEOR, optNewEnviron:
		return true
	}
	return false
}

// acceptUs lists the options we are willing to enable on our side.
func acceptUs(opt byte) bool {
	return opt == optBinary || opt == optEOR
}

func (n *negotiator) reply(verb, opt byte) error {
	return writeRaw(n.conn, []byte{tnIAC, verb, opt})
}

func (n *negotiator) handle(ev tnEvent) error {
	if ev.kind == evSB {
		n.handleSB(ev.sb)
		return nil
	}
	if tracing() {
		debug(fmt.Sprintf("negotiation: got %02x %02x", ev.verb, ev.opt))
	}
	opt := ev.opt
	switch ev.verb {
	case tnWILL:
		switch n.him[opt] {
		case optRequested:
			n.him[opt] = optOn // answer to our DO
		case optOn:
			// already on, nothing to say
		default:
			if acceptHim(opt) {
				n.him[opt] = optOn
				return n.reply(tnDO, opt)
			}
			n.him[opt] = optRefused
			return n.reply(tnDONT, opt)
		}
	case tnWONT:
		prev := n.him[opt]
		n.him[opt] = optRefused
		if prev == optOn {
			return n.reply(tnDONT, opt)
		}
	case tnDO:
		switch n.us[opt] {
		case optRequested:
			n.us[opt] = optOn // answer to our WILL
		case optOn:
		default:
			if acceptUs(opt) {
				n.us[opt] = optOn
				return n.reply(tnWILL, opt)
			}
			n.us[opt] = optRefused
			return n.reply(tnWONT, opt)
		}
	case tnDONT:
		prev := n.us[opt]
		n.us[opt] = optRefused
		if prev == optOn {
			return n.reply(tnWONT, opt)
		}
	}
	return nil
}

func (n *negotiator) handleSB(sb []byte) {
	if len(sb) < 2 {
		return
	}
	switch sb[0] {
	case optTermType:
		if sb[1] == sbIS && !n.gotTType {
			n.ttype = string(sb[2:])
			n.gotTType = true
		}
	case optNewEnviron:
		if sb[1] == sbIS || sb[1] == sbINFO {
			parseEnviron(sb[2:], n.env)
			if sb[1] == sbIS {
				n.gotEnv = true
			}
		}
	}
}

// parseEnviron decodes the variable list of a NEW-ENVIRON IS/INFO message:
// a sequence of (VAR|USERVAR) name [VALUE value], where ESC quotes the next
// byte so names and values may contain the tag bytes themselves.
func parseEnviron(b []byte, into map[string]string) {
	i := 0
	for i < len(b) {
		tag := b[i]
		i++
		if tag != envVAR && tag != envUSRVAR {
			continue // stray byte; resynchronise on the next tag
		}
		var name, value string
		name, i = envString(b, i)
		if i < len(b) && b[i] == envVALUE {
			value, i = envString(b, i+1)
		}
		if name != "" {
			into[name] = value
		}
	}
}

// envString reads a name or value starting at b[i] up to the next
// unescaped tag byte and returns it with the index of that tag.
func envString(b []byte, i int) (string, int) {
	var s []byte
	for i < len(b) {
		switch b[i] {
		case envVAR, envVALUE, envUSRVAR:
			return string(s), i
		case envESC:
			if i+1 < len(b) {
				s = append(s, b[i+1])
			}
			i += 2
			continue
		}
		s = append(s, b[i])
		i++
	}
	return string(s), i
}

// UnNegotiateTelnet turns the TN5250 options back off, so the connection
// can be handed to a plain telnet application, and then discards whatever
// the client sends back for up to timeout (half a second after each burst).
// The client's answers are not checked. The library's state for conn is
// dropped (see Forget).
func UnNegotiateTelnet(conn net.Conn, timeout time.Duration) error {
	if err := writeRaw(conn, []byte{
		tnIAC, tnWONT, optEOR, tnIAC, tnWONT, optBinary,
		tnIAC, tnDONT, optBinary, tnIAC, tnDONT, optEOR,
		tnIAC, tnDONT, optTermType, tnIAC, tnDONT, optNewEnviron,
	}); err != nil {
		return err
	}
	Forget(conn)
	return flushConnection(conn, timeout)
}

// flushConnection reads and discards input until nothing arrives for the
// given time.
func flushConnection(conn net.Conn, timeout time.Duration) error {
	defer conn.SetReadDeadline(time.Time{})
	buf := make([]byte, 1024)
	for {
		if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		_, err := conn.Read(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return nil
			}
			return err
		}
		timeout = time.Second / 2
	}
}
