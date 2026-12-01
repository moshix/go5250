// Command example3 is a multi-user chat room that shows selective screen
// updates on a 5250.
//
// Each session draws the whole screen once and then waits in
// ShowScreenOpts for the operator to press Enter. When somebody else
// posts, a background goroutine of every other session rewrites just the
// message area with
//
//	ScreenOpts{NoClear: true, NoResponse: true}
//
// That update is a Write To Display with no control bits and no input
// fields: the terminal changes the cells and nothing else. The keyboard
// stays unlocked, the cursor stays where it is, the half-typed line in
// the input field stays (and keeps its modified flag) and the Read MDT
// Fields the first goroutine is waiting on is still pending. When the
// operator finally presses Enter, the message goes out as if nothing had
// happened.
//
// The tricky part is ordering the two writers on one connection, which
// paintMu does; see chatter.show and chatter.repaint.
//
// Run it with
//
//	go run ./example3 -port 2300
//
// and connect two or more TN5250 clients ("tn5250 localhost:2300").
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/moshix/go5250"
)

func main() {
	port := flag.Int("port", 2300, "TCP port to listen on")
	flag.Parse()

	r := newRoom()
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("chat listening on %s", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			if err := serve(conn, r); err != nil {
				log.Printf("%s: %v", conn.RemoteAddr(), err)
			}
		}()
	}
}

// serve runs one connection: negotiation, nickname, chat.
func serve(conn net.Conn, r *room) error {
	defer conn.Close()
	defer go5250.Forget(conn)

	dev, err := go5250.NegotiateTelnet(conn)
	if err != nil {
		return err
	}
	c := &chatter{conn: conn, cp: dev.Codepage(), room: r}

	m, err := c.pickNick()
	if err != nil || m == nil {
		return err // nil m: F3 on the nickname screen
	}
	c.me = m
	defer r.leave(m)
	return c.chat()
}

// chatter is one session.
type chatter struct {
	conn net.Conn
	cp   go5250.Codepage
	room *room
	me   *member

	// paintMu orders the full screen paints of the main goroutine and the
	// partial ones of the repainter. stopped, guarded by it, is set when
	// the session leaves the chat screen; no repaint happens after that.
	paintMu sync.Mutex
	stopped bool
}

// Screen layout (24x80, nothing beyond column 78).
const (
	msgFirstRow = 2
	msgRows     = 18 // rows 2..19
	// Message text goes in columns 1..77 after the attribute in column 0.
	// Coloured text is followed by a normal attribute, which takes
	// column 78.
	lineWidth = 77
	onlineRow = 20
	inputRow  = 21
	inputCol  = 5  // attribute; the text starts in column 6
	inputLen  = 72 // columns 6..77, the ending attribute goes in 78
	nickLen   = 10

	fInput  = "input"
	fStatus = "status"
	fNick   = "nick"
	fErr    = "err"
)

// writeTimeout bounds every write to a terminal. A variable so the tests
// can shorten it.
var writeTimeout = 10 * time.Second

// fit returns the longest prefix of s that takes at most n screen cells
// of code page cp (nil: the default). Cells rather than characters: on a
// DBCS code page a double-byte character takes two cells and each shift
// byte one, so counting runes could push text into column 79.
func fit(cp go5250.Codepage, s string, n int) string {
	r := []rune(s)
	for len(r) > 0 && go5250.Cells(cp, string(r)) > n {
		r = r[:len(r)-1]
	}
	return string(r)
}

// pad cuts or blank-pads s to exactly n cells. A partial update has to
// overwrite every cell of the old text, so each line is sent at full
// width.
func pad(cp go5250.Codepage, s string, n int) string {
	t := fit(cp, s, n)
	return t + strings.Repeat(" ", n-go5250.Cells(cp, t))
}

// indent starts continuation lines, under the text after the time stamp.
const indent = "      "

// wrap splits s into lines of at most width cells, at blanks where
// possible.
func wrap(cp go5250.Codepage, s string, width int) []string {
	var out []string
	for go5250.Cells(cp, s) > width {
		head := []rune(fit(cp, s, width))
		cut := len(head)
		// Break at the last blank of the line that fits (or the one
		// right after it), unless that would leave the line less than
		// half full.
		r := []rune(s)
		for i := cut; i > cut/2; i-- {
			if i < len(r) && r[i] == ' ' {
				cut = i
				break
			}
		}
		if cut == 0 {
			cut = 1 // width too small for even one character
		}
		out = append(out, string(r[:cut]))
		s = indent + strings.TrimLeft(string(r[cut:]), " ")
	}
	return append(out, s)
}

type line struct {
	text  string
	color go5250.Color
}

// messageLines formats the log for the message area and returns the last
// msgRows lines.
func messageLines(cp go5250.Codepage, msgs []message, me string) []line {
	var lines []line
	for _, m := range msgs {
		stamp := m.When.Format("15:04")
		var text string
		color := go5250.Green
		switch {
		case m.System:
			text = stamp + " *** " + m.Text
			// Pink rather than turquoise: turquoise and yellow always come
			// with column separators on a 5250, dots in every cell.
			color = go5250.Pink
		default:
			text = stamp + " " + m.From + ": " + m.Text
			if m.From == me {
				color = go5250.White
			}
		}
		for _, l := range wrap(cp, text, lineWidth) {
			lines = append(lines, line{l, color})
		}
	}
	if len(lines) > msgRows {
		lines = lines[len(lines)-msgRows:]
	}
	return lines
}

// messageArea is everything a repaint sends: the online list and the
// message rows. Output fields only, so it can go out as a NoClear update
// while a read is pending.
func messageArea(cp go5250.Codepage, msgs []message, nicks []string,
	me string) go5250.Screen {

	s := make(go5250.Screen, 0, msgRows+2)
	s = append(s, go5250.Field{Row: 0, Col: 60, Content: pad(cp,
		fmt.Sprintf("%d online", len(nicks)), 18)})
	lines := messageLines(cp, msgs, me)
	for i := 0; i < msgRows; i++ {
		l := line{color: go5250.Green}
		if i < len(lines) {
			l = lines[i]
		}
		// The attribute in column 0 sets this row's colour; the blank
		// padding wipes whatever the row showed before.
		s = append(s, go5250.Field{Row: msgFirstRow + i, Col: 0,
			Color: l.color, Content: pad(cp, l.text, lineWidth)})
	}
	s = append(s, go5250.Field{Row: onlineRow, Col: 0, Color: go5250.Blue,
		Content: pad(cp, "Here: "+strings.Join(nicks, " "), lineWidth)})
	return s
}

// chatScreen is the full screen.
func chatScreen(cp go5250.Codepage, msgs []message, nicks []string,
	me string) go5250.Screen {

	s := go5250.Screen{
		{Row: 0, Col: 1, Intense: true, Content: "go5250 chat"},
		{Row: 0, Col: 14, Content: "as " + me},
		{Row: 1, Col: 0, Color: go5250.Blue,
			Content: strings.Repeat("-", lineWidth)},
		{Row: inputRow, Col: 0, Content: "Say:"},
		{Row: inputRow, Col: inputCol, Name: fInput, Write: true,
			Length: inputLen, Highlighting: go5250.Underscore},
		{Row: 22, Col: 0, Name: fStatus, Color: go5250.Red},
		{Row: 23, Col: 1, Content: "Enter=Send   F3=Quit   F5=Refresh"},
	}
	return append(s, messageArea(cp, msgs, nicks, me)...)
}

// show paints the full chat screen and waits for a key.
//
// paintMu is held from taking the snapshot of the room until the screen
// has been written, and released right after the send, before
// ShowScreenOpts starts waiting. Without that a repaint could slip in
// between: built from a newer log, sent first, and then wiped by this
// older full screen. Holding the lock while waiting for the operator would
// block every repaint, so it must be released exactly at that point.
func (c *chatter) show(status string) (go5250.Response, error) {
	c.paintMu.Lock()
	// The write deadline keeps a terminal that stopped reading from
	// holding paintMu forever. showLock clears it together with the
	// unlock, while still holding the lock, so it can never clear a
	// deadline the repainter has set in the meantime.
	c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))

	msgs, nicks := c.room.view(msgRows)
	return go5250.ShowScreenOpts(chatScreen(c.cp, msgs, nicks, c.me.Nick),
		map[string]string{fStatus: pad(c.cp, status, lineWidth)}, c.conn,
		go5250.ScreenOpts{
			CursorRow: inputRow, CursorCol: inputCol + 1,
			Codepage: c.cp,
			// ShowScreenOpts calls SendLock.Unlock exactly once: right
			// after the screen is written, or before returning an error
			// if it never gets that far. That replaces the
			// PostSendCallback, sync.Once and defer that releasing
			// paintMu took before SendLock existed.
			SendLock: showLock{c},
		})
}

// showLock is the SendLock of a full screen paint: paintMu, with the
// write deadline cleared just before it is released.
type showLock struct{ c *chatter }

func (l showLock) Lock() { l.c.paintMu.Lock() }

func (l showLock) Unlock() {
	l.c.conn.SetWriteDeadline(time.Time{})
	l.c.paintMu.Unlock()
}

// repaint rewrites the message area in place. It reports false once the
// session has stopped or the connection failed.
//
// A terminal that stops reading (a hung client, a dead link that TCP
// hasn't noticed yet) would block the write forever, with paintMu held.
// The write deadline bounds that. A write that fails or times out may
// have sent half a record, so the connection is beyond repair: closing it
// makes the main goroutine's pending read fail, which ends the session
// and takes the member out of the room.
func (c *chatter) repaint() bool {
	c.paintMu.Lock()
	defer c.paintMu.Unlock()
	if c.stopped {
		return false
	}
	msgs, nicks := c.room.view(msgRows)
	c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := go5250.ShowScreenOpts(
		messageArea(c.cp, msgs, nicks, c.me.Nick), nil, c.conn,
		go5250.ScreenOpts{NoClear: true, NoResponse: true,
			Codepage: c.cp})
	c.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		c.conn.Close()
		return false
	}
	return true
}

// repainter runs in the background for as long as the chat screen is up.
func (c *chatter) repainter(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case <-c.me.wake:
			if !c.repaint() {
				return
			}
		}
	}
}

// chat is the main loop of the chat screen.
func (c *chatter) chat() error {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.repainter(done)
	}()
	// On the way out: first mark the session stopped under paintMu, so a
	// repaint that is about to start sees it and one in progress finishes
	// before we go on; then wake the repainter and wait for it to exit.
	// After this nothing but this goroutine writes to the connection.
	defer func() {
		c.paintMu.Lock()
		c.stopped = true
		c.paintMu.Unlock()
		close(done)
		wg.Wait()
	}()

	status := ""
	for {
		resp, err := c.show(status)
		if err != nil {
			return err
		}
		status = ""
		switch resp.AID {
		case go5250.AIDPF3:
			return nil
		case go5250.AIDEnter:
			if text := resp.Values[fInput]; text != "" {
				c.room.post(c.me, text)
			}
		case go5250.AIDPF5, go5250.AIDClear:
			// The loop redraws everything.
		default:
			status = go5250.AIDtoString(resp.AID) + " is not used here."
		}
	}
}

var nickScreen = go5250.Screen{
	{Row: 0, Col: 1, Intense: true, Content: "go5250 chat"},
	{Row: 4, Col: 10, Content: "Welcome. Choose a nickname for the chat " +
		"room."},
	{Row: 7, Col: 10, Content: "Nickname . . ."},
	{Row: 7, Col: 25, Name: fNick, Write: true, Length: nickLen,
		Highlighting: go5250.Underscore},
	{Row: 21, Col: 1, Name: fErr, Color: go5250.Red},
	{Row: 22, Col: 1, Content: "Enter=Join   F3=Quit"},
}

var nickRules = go5250.Rules{
	fNick: {Validator: go5250.NonBlank, ErrorText: "Type a nickname."},
}

// pickNick asks for a nickname until it is free and joins the room. It
// returns nil and no error if the operator pressed F3.
func (c *chatter) pickNick() (*member, error) {
	values := map[string]string{}
	for {
		resp, err := go5250.HandleScreen(nickScreen, nickRules, values,
			[]go5250.AID{go5250.AIDEnter}, []go5250.AID{go5250.AIDPF3},
			fErr, 7, 26, c.conn, c.cp)
		if err != nil {
			return nil, err
		}
		if resp.AID == go5250.AIDPF3 {
			return nil, nil
		}
		nick := resp.Values[fNick]
		m, err := c.room.join(nick)
		if errors.Is(err, errNickTaken) {
			values = map[string]string{fNick: nick,
				fErr: nick + " is already in the room, pick another."}
			continue
		}
		return m, err
	}
}
