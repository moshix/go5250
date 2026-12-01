package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/moshix/go5250"
)

// The demo message sent with Write Error Code (F7).
const wecText = "This is Write Error Code. Press Reset to go on, or Help."

// session shows the connection screen until F3, an idle disconnect or a
// server shutdown.
//
// The idle timeout works like this: every wait for the operator has a read
// deadline. When it expires the terminal still has our read pending and
// the operator may have been half way through something, so instead of
// redrawing we send a small NoClear update with a warning on the status
// line and wait again, for the grace period. A key in that time starts
// over; another timeout ends the session.
func (s *server) session(conn net.Conn, dev go5250.DevInfo) error {
	cp := dev.Codepage()
	if cp == nil {
		cp = go5250.Codepage037() // what the library uses then, too
	}
	v := describe(dev, s.idle, s.grace)
	opts := go5250.ScreenOpts{AltScreen: dev, Codepage: cp}

	warned := false // the "still there?" notice is up
	wec := ""       // text for Write Error Code after the next screen
	for {
		var screen go5250.Screen
		var o go5250.ScreenOpts
		wait := s.idle
		if warned {
			// Only the status line, over the screen that is up. It has
			// no input fields, so it leaves the screen alone and issues a
			// new read, which we wait on.
			screen = statusScreen(v, "Still there? Press any key, or you "+
				"will be disconnected in "+s.grace.String()+".")
			o = go5250.ScreenOpts{NoClear: true, AltScreen: dev,
				Codepage: cp}
			wait = s.grace
		} else {
			screen = infoScreen(v)
			o = opts
			if wec != "" {
				// Write Error Code has to come after the screen (a new
				// screen would clear it) and before we start waiting.
				// PostSendCallback runs exactly there. The keyboard locks
				// until the operator presses Reset; our read stays
				// pending meanwhile.
				text := wec
				o.PostSendCallback = func(any) error {
					return go5250.WriteErrorLine(conn, text, cp)
				}
				wec = ""
			}
		}

		// Set our deadline first, then look at the context; see
		// server.shutdown for why this order is safe.
		conn.SetReadDeadline(time.Now().Add(wait))
		if s.ctx.Err() != nil {
			return s.bye(conn, cp, "The server is shutting down.")
		}
		resp, err := go5250.ShowScreenOpts(screen, nil, conn, o)
		conn.SetReadDeadline(time.Time{})

		if errors.Is(err, os.ErrDeadlineExceeded) {
			switch {
			case s.ctx.Err() != nil:
				return s.bye(conn, cp, "The server is shutting down.")
			case warned:
				return s.bye(conn, cp, "Disconnected after "+
					(s.idle+s.grace).String()+" without input.")
			}
			warned = true
			go5250.SoundAlarm(conn)
			continue
		}
		if err != nil {
			return err
		}
		warned = false

		switch resp.AID {
		case go5250.AIDPF3:
			return s.bye(conn, cp, "Goodbye.")
		case go5250.AIDPF5:
			v.Light = !v.Light
			if err := go5250.SetMessageLight(conn, v.Light); err != nil {
				return err
			}
			v.Status = "Message light " + onOff(v.Light) + "."
		case go5250.AIDPF6:
			if err := go5250.SoundAlarm(conn); err != nil {
				return err
			}
			v.Status = "Alarm sounded."
		case go5250.AIDPF7:
			wec = wecText
			v.Status = "Write Error Code sent."
		case go5250.AIDHelpError:
			// Help in the error state: the terminal sends the error code
			// instead of an AID. The host is expected to answer with
			// another Write Error Code (the help text).
			wec = fmt.Sprintf("Help for code %04d: the host put the "+
				"message here. Press Reset.", resp.ErrorCode)
			v.Status = "Help pressed in the error state."
		default:
			v.Status = ""
		}
	}
}

// bye shows a last screen, turns the message light off and ends the
// session. Errors don't matter any more at this point.
func (s *server) bye(conn net.Conn, cp go5250.Codepage, text string) error {

	go5250.SetMessageLight(conn, false)
	go5250.ShowScreenOpts(byeScreen(cp, text), nil, conn,
		go5250.ScreenOpts{NoResponse: true, Codepage: cp})
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
