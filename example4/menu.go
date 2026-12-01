package main

import (
	"fmt"
	"net"
	"strconv"

	"github.com/moshix/go5250"
)

// menuData carries messages to the main menu: Info for good news from the
// transaction that returned here, Err for a problem with the last
// selection.
type menuData struct {
	Info string
	Err  string
}

const (
	fOption = "option"
	fWho    = "who"
)

var menuScreen = go5250.Screen{
	{Row: 0, Col: 2, Content: "MAIN"},
	{Row: 0, Col: 34, Intense: true, Content: "Main Menu"},
	{Row: 0, Col: 62, Content: "User:"},
	{Row: 0, Col: 68, Name: fWho}, // up to 10 characters, cols 69..78
	{Row: 2, Col: 2, Content: "Select one of the following:"},
	{Row: 4, Col: 6, Content: "1. Enter an order"},
	{Row: 5, Col: 6, Content: "2. Work with my orders"},
	{Row: 6, Col: 6, Content: "3. Help"},
	{Row: 8, Col: 5, Content: "90. Sign off"},

	{Row: 18, Col: 2, Content: "Selection"},
	{Row: 19, Col: 2, Content: "===>"},
	{Row: 19, Col: 7, Name: fOption, Write: true, Length: 2,
		NumericOnly: true, Highlighting: go5250.Underscore},

	{Row: 20, Col: 1, Name: fInfo, Color: go5250.White},
	{Row: 21, Col: 1, Name: fErr, Color: go5250.Red},
	{Row: 22, Col: 1, Content: "F1=Help   F3=Exit   F12=Cancel"},
}

var menuRules = go5250.Rules{
	// NumericOnly lets the operator type digits but also + - , . and
	// blanks, so the host checks for a real number. Reset clears the
	// selection when the menu is shown again with an error.
	fOption: {Validator: go5250.IsInteger, Reset: true,
		ErrorText: "Type the number of an option and press Enter."},
}

var menuHelp = helpPage{
	Title: "Main Menu Help",
	Lines: []string{
		"Type the number of an option on the selection line, then Enter.",
		"",
		"F3 signs you off from any screen. F12 goes back one screen;",
		"on the main menu that is the sign on screen. Clear redraws.",
	},
}

func menuValues(d menuData, who string,
	cp go5250.Codepage) map[string]string {

	return map[string]string{
		fWho:  fit(cp, who, 10),
		fInfo: fit(cp, d.Info, msgWidth),
		fErr:  fit(cp, d.Err, msgWidth),
	}
}

// menu is the main menu. data is a menuData.
func (s *session) menu(conn net.Conn, dev go5250.DevInfo,
	data any) (go5250.Tx, any, error) {

	d, _ := data.(menuData)
	resp, err := go5250.HandleScreen(menuScreen, menuRules,
		menuValues(d, s.user.ID, dev.Codepage()),
		[]go5250.AID{go5250.AIDEnter},
		[]go5250.AID{go5250.AIDPF1, go5250.AIDPF3, go5250.AIDPF12,
			go5250.AIDClear},
		fErr, 19, 8, conn, dev.Codepage())
	if err != nil {
		return nil, nil, err
	}

	switch resp.AID {
	case go5250.AIDPF3:
		return s.signoff, nil, nil
	case go5250.AIDPF12:
		// Cancel from the top level goes back to sign on.
		s.user = nil
		return s.login, loginData{}, nil
	case go5250.AIDClear:
		return s.menu, d, nil
	case go5250.AIDPF1:
		// help gets no data of its own; what it is handed is passed back
		// to the menu, which then shows a fresh screen.
		return help(menuHelp, s.menu), menuData{}, nil
	}

	// IsInteger already passed, so Atoi can't fail.
	n, _ := strconv.Atoi(resp.Values[fOption])
	switch n {
	case 1:
		return s.orderEntry, orderForm{}, nil
	case 2:
		return s.listOrders, nil, nil
	case 3:
		return help(menuHelp, s.menu), menuData{}, nil
	case 90:
		return s.signoff, nil, nil
	}
	return s.menu, menuData{Err: fmt.Sprintf("Option %d is not on the "+
		"menu.", n)}, nil
}
