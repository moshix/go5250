// This file is part of https://github.com/moshix/go5250/

package go5250

import "net"

// Tx is one transaction of an application. It is called with the
// connection, the terminal's DevInfo and the data the previous transaction
// returned, and returns the next transaction to run (nil to stop), the
// data for it, and an error. A non-nil error stops RunTransactions and is
// returned from it; it is not passed on to another transaction.
type Tx func(conn net.Conn, dev DevInfo, data any) (next Tx, newdata any,
	err error)

// RunTransactions runs initial and then every transaction it chains to,
// until one returns a nil next transaction (RunTransactions returns nil)
// or an error (returned). data is passed to the initial transaction and
// may be nil. dev may be nil, in which case the transactions get a DevInfo
// for a plain 24x80 terminal.
//
// When RunTransactions returns, the library's state for conn is dropped
// (see Forget); the connection itself is left open for the caller to
// close.
func RunTransactions(conn net.Conn, dev DevInfo, initial Tx,
	data any) error {

	defer Forget(conn)

	if dev == nil {
		dev = &deviceInfo{rows: 24, cols: 80, termtype: "DEFAULT",
			env: map[string]string{}}
	}
	next := initial
	var err error
	for next != nil {
		next, data, err = next(conn, dev, data)
		if err != nil {
			return err
		}
	}
	return nil
}
