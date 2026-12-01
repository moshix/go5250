// Command example4 shows how to structure a go5250 application with
// RunTransactions: every screen is a Tx function that shows one screen,
// looks at what the operator did and returns the next Tx plus the data it
// needs. There is no central loop and no state machine to maintain.
//
// The application is a tiny order entry system:
//
//	sign on -> main menu -> enter an order / list my orders / help
//
// It demonstrates
//   - transactions as methods on a per-connection session struct, so they
//     share the signed-on user without globals;
//   - typed structs as the data passed between transactions (loginData,
//     menuData, orderForm), with the type assertion done once at the top
//     of each transaction;
//   - HandleScreen with Rules: NonBlank, IsInteger, MustChange, and Reset
//     on the password so it is never sent back to the terminal;
//   - business errors carried back to the previous screen by returning the
//     same transaction with an error message in its data;
//   - a help transaction built by a closure that returns to whoever called
//     it, with that caller's data untouched;
//   - the usual 5250 keys: F3 exits, F12 cancels back one level, Clear
//     redraws the screen.
//
// Run it with
//
//	go run ./example4 -port 2300
//
// and connect a TN5250 client, e.g. "tn5250 localhost:2300". Sign on as
// DEMO with password 5250.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"

	"github.com/moshix/go5250"
)

func main() {
	port := flag.Int("port", 2300, "TCP port to listen on")
	flag.Parse()

	db := newStore()
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s, sign on as DEMO / 5250", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			if err := handle(conn, db); err != nil {
				log.Printf("%s: %v", conn.RemoteAddr(), err)
			}
		}()
	}
}

// handle runs one terminal session from telnet negotiation to sign off.
func handle(conn net.Conn, db *store) error {
	defer conn.Close()
	// NegotiateTelnet forgets the connection's library state when it
	// fails and RunTransactions when it returns, so this is only a safety
	// net. Forget is harmless on a connection already forgotten.
	defer go5250.Forget(conn)

	dev, err := go5250.NegotiateTelnet(conn)
	if err != nil {
		if errors.Is(err, go5250.ErrNo5250) ||
			errors.Is(err, go5250.ErrUnknownTerminal) {
			return fmt.Errorf("not a 5250 display: %w", err)
		}
		return err
	}

	sess := &session{db: db}
	return go5250.RunTransactions(conn, dev, sess.login, loginData{})
}

// session is the state of one connection. The transactions are methods on
// it, so each one can see who is signed on.
type session struct {
	db   *store
	user *user // nil until sign on succeeded
}

// fit cuts s to at most n screen cells of code page cp (nil: the
// default). The library cuts output text at the next field, but a message
// must also leave room for the ending attribute and stay clear of the
// last column, so it is cut to the room the layout gives it. Cells, not
// characters: on a DBCS code page a double-byte character takes two cells
// and each shift byte one.
func fit(cp go5250.Codepage, s string, n int) string {
	r := []rune(s)
	for len(r) > 0 && go5250.Cells(cp, string(r)) > n {
		r = r[:len(r)-1]
	}
	return string(r)
}

// msgWidth is the room for a message in the "err" and "info" fields: the
// field attribute is in column 1 and the text in columns 2..77. Coloured
// text is followed by a normal attribute, which takes column 78.
const msgWidth = 76
