package main

import (
	"net"

	"github.com/moshix/go5250"
)

// loginData is what the sign on transaction accepts: the user name to show
// again and an error from the previous attempt.
type loginData struct {
	User string
	Err  string
}

// Field names of the sign on screen.
const (
	fUser     = "user"
	fPassword = "password"
	fErr      = "err"
	fInfo     = "info"
)

var loginScreen = go5250.Screen{
	{Row: 0, Col: 2, Content: "SIGNON"},
	{Row: 0, Col: 35, Intense: true, Content: "Sign On"},
	{Row: 0, Col: 62, Content: "System: GO5250"},
	{Row: 2, Col: 2, Content: "Welcome to the go5250 transactions example."},

	{Row: 5, Col: 16, Content: "User . . . . . . ."},
	{Row: 5, Col: 36, Name: fUser, Write: true, Length: 10,
		Uppercase: true, Highlighting: go5250.Underscore},
	{Row: 6, Col: 16, Content: "Password . . . . ."},
	// Hidden makes this a non-display field: the operator types blind.
	{Row: 6, Col: 36, Name: fPassword, Write: true, Length: 10,
		Hidden: true},

	{Row: 9, Col: 16, Content: "Sign on as DEMO, password 5250."},

	{Row: 21, Col: 1, Name: fErr, Color: go5250.Red},
	{Row: 22, Col: 1, Content: "F1=Help   F3=Exit"},
}

var loginRules = go5250.Rules{
	fUser: {Validator: go5250.NonBlank, ErrorText: "Type your user name."},
	// Reset puts the password back to empty whenever the screen is shown
	// again after an error, so a password never travels back to the
	// terminal.
	fPassword: {Validator: go5250.NonBlank, Reset: true,
		ErrorText: "Type your password."},
}

var loginHelp = helpPage{
	Title: "Sign On Help",
	Lines: []string{
		"Type your user name and password and press Enter.",
		"",
		"The password field is non-display: what you type is not shown,",
		"and it is cleared every time this screen comes back.",
		"",
		"This demo knows one user: DEMO with password 5250.",
	},
}

// loginValues fills the sign on screen from its data.
func loginValues(d loginData, cp go5250.Codepage) map[string]string {
	return map[string]string{
		fUser: fit(cp, d.User, 10),
		fErr:  fit(cp, d.Err, msgWidth),
	}
}

// login is the first transaction. data is a loginData.
func (s *session) login(conn net.Conn, dev go5250.DevInfo,
	data any) (go5250.Tx, any, error) {

	d, _ := data.(loginData) // a nil data is an empty loginData

	resp, err := go5250.HandleScreen(loginScreen, loginRules, loginValues(d, dev.Codepage()),
		[]go5250.AID{go5250.AIDEnter},
		[]go5250.AID{go5250.AIDPF1, go5250.AIDPF3, go5250.AIDClear},
		fErr, 5, 37, conn, dev.Codepage())
	if err != nil {
		return nil, nil, err
	}

	switch resp.AID {
	case go5250.AIDPF3:
		return nil, nil, nil // not signed on yet, nothing to sign off
	case go5250.AIDClear:
		// Clear wipes the terminal and sends no field data: draw the
		// screen again as it was.
		return s.login, d, nil
	case go5250.AIDPF1:
		// Keep what the operator typed (except the password) for when
		// help returns here.
		return help(loginHelp, s.login), loginData{User: resp.Values[fUser]},
			nil
	}

	u, ok := s.db.signOn(resp.Values[fUser], resp.Values[fPassword])
	if !ok {
		// Run this transaction again with an error: that is how a
		// failure the Rules can't detect gets back to the operator.
		return s.login, loginData{User: resp.Values[fUser],
			Err: "User or password not correct."}, nil
	}
	s.user = &u
	return s.menu, menuData{Info: "Welcome, " + u.Name + "."}, nil
}

// signoff says goodbye and ends RunTransactions.
func (s *session) signoff(conn net.Conn, dev go5250.DevInfo,
	_ any) (go5250.Tx, any, error) {

	who := "Goodbye."
	if s.user != nil {
		who = "Goodbye, " + s.user.Name + "."
	}
	s.user = nil
	_, err := go5250.ShowScreenOpts(signoffScreen(who, dev.Codepage()), nil, conn,
		go5250.ScreenOpts{NoResponse: true, Codepage: dev.Codepage()})
	return nil, nil, err
}

func signoffScreen(text string, cp go5250.Codepage) go5250.Screen {
	return go5250.Screen{
		{Row: 10, Col: 20, Intense: true, Content: fit(cp, text, 57)},
		{Row: 12, Col: 20, Content: "You have been signed off."},
	}
}
