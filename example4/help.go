package main

import (
	"net"

	"github.com/moshix/go5250"
)

// helpPage is the text of one help screen.
type helpPage struct {
	Title string
	Lines []string
}

// Help text starts on this row and may use this many rows.
const (
	helpFirstRow = 3
	helpRows     = 17 // rows 3..19
)

func helpScreen(p helpPage) go5250.Screen {
	s := go5250.Screen{
		{Row: 0, Col: 2, Content: "HELP"},
		{Row: 0, Col: 30, Intense: true, Content: fit(nil, p.Title, 47)},
	}
	for i, line := range p.Lines {
		if i == helpRows {
			break
		}
		s = append(s, go5250.Field{Row: helpFirstRow + i, Col: 1,
			Content: fit(nil, line, msgWidth)})
	}
	return append(s,
		go5250.Field{Row: 21, Col: 1, Name: fErr, Color: go5250.Red},
		go5250.Field{Row: 22, Col: 1,
			Content: "Enter=Return   F3=Return   F12=Cancel"})
}

// help returns a transaction that shows p and then goes back to ret.
//
// The closure is what makes help reusable: it doesn't know or care who
// called it. Whatever data it is given is handed to ret untouched, so the
// caller can stash its screen contents there and find them again when the
// operator comes back.
func help(p helpPage, ret go5250.Tx) go5250.Tx {
	screen := helpScreen(p)
	return func(conn net.Conn, dev go5250.DevInfo,
		data any) (go5250.Tx, any, error) {

		for {
			resp, err := go5250.HandleScreen(screen, nil, nil,
				[]go5250.AID{go5250.AIDEnter, go5250.AIDPF3,
					go5250.AIDPF12},
				[]go5250.AID{go5250.AIDClear},
				fErr, 0, 0, conn, dev.Codepage())
			if err != nil {
				return nil, nil, err
			}
			if resp.AID != go5250.AIDClear {
				break // Clear just draws the help again
			}
		}
		// Every accepted key returns to the caller. In help F3 means
		// "leave help", not "leave the application".
		return ret, data, nil
	}
}
