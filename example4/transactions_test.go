package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250"
	"github.com/moshix/go5250/internal/fake5250"
	"github.com/moshix/go5250/internal/screentest"
)

// longestLibraryError is the longest message HandleScreen itself puts in
// the error field: "<key name>: unknown key".
const longestLibraryError = "Record Backspace: unknown key"

// checkWithErrors checks screen once per message that can end up in the
// error field, on top of the given values.
func checkWithErrors(t *testing.T, name string, screen go5250.Screen,
	values map[string]string, rules go5250.Rules) {

	t.Helper()
	msgs := []string{"", longestLibraryError, screentest.Long(200)}
	for _, r := range rules {
		msgs = append(msgs, r.ErrorText)
	}
	for _, m := range msgs {
		v := make(map[string]string, len(values)+1)
		for k, val := range values {
			v[k] = val
		}
		// Messages longer than the room are cut by fit, as the
		// transactions do; HandleScreen's own messages are short enough.
		v[fErr] = fit(nil, m, msgWidth)
		screentest.Check(t, name, screen, v, 24, 80)
	}
}

func TestScreensFit(t *testing.T) {
	long := screentest.Long(200)

	checkWithErrors(t, "login", loginScreen,
		loginValues(loginData{User: long, Err: long}, nil), loginRules)

	checkWithErrors(t, "menu", menuScreen,
		menuValues(menuData{Info: long, Err: long}, long, nil), menuRules)

	full := orderForm{Customer: screentest.Long(30), Item: "WWWWWWWW",
		Quantity: "99999", Note: screentest.Long(50), Err: long}
	checkWithErrors(t, "order", orderScreen, orderValues(full, nil),
		orderRules(orderForm{}))
	checkWithErrors(t, "order (placeholder)", orderScreen,
		orderValues(orderForm{}, nil), orderRules(orderForm{}))

	var orders []order
	for i := 0; i < listRows+5; i++ {
		orders = append(orders, order{Number: 999999, Item: "WWWW",
			Quantity: 999, Customer: screentest.Long(30)})
	}
	for _, n := range []int{0, 1, listRows, len(orders)} {
		checkWithErrors(t, fmt.Sprintf("list %d", n),
			listScreen(orders[:n], nil), nil, nil)
	}

	for _, p := range []helpPage{loginHelp, menuHelp, orderHelp,
		{Title: long, Lines: strings.Split(strings.Repeat(long+"\n", 30),
			"\n")}} {
		checkWithErrors(t, "help "+fit(nil, p.Title, 20), helpScreen(p), nil,
			nil)
	}

	screentest.Check(t, "signoff", signoffScreen(long, nil), nil, 24, 80)
}

// TestEndToEnd drives the real handler over a pipe: a failed sign on, the
// menu, the order screen with Rules errors and business errors, help and
// back, saving, the order list, and F3.
func TestEndToEnd(t *testing.T) {
	conn, term := screentest.NewTerminal(t, fake5250.Options{})
	done := make(chan error, 1)
	go func() { done <- handle(conn, newStore()) }()

	// step waits for text and for the keyboard, then checks the screen.
	step := func(text string) {
		t.Helper()
		screentest.WaitText(t, term, text)
		screentest.WaitReady(t, term)
		screentest.CheckTerminal(t, term)
	}
	retype := func(row, col int, text string) {
		t.Helper()
		term.SetCursor(row, col)
		if err := term.EraseEOF(); err != nil {
			t.Fatal(err)
		}
		if err := term.Type(text); err != nil {
			t.Fatal(err)
		}
	}

	step("Sign On")
	screentest.TypeAt(t, term, 5, 37, "demo")
	screentest.TypeAt(t, term, 6, 37, "nope")
	screentest.Press(t, term, go5250.AIDEnter)

	step("User or password not correct.")
	screentest.RowHas(t, term, 5, "DEMO") // Uppercase field, kept
	if strings.Contains(term.Row(6), "nope") {
		t.Errorf("password not reset: %q", term.Row(6))
	}
	screentest.TypeAt(t, term, 6, 37, "5250")
	screentest.Press(t, term, go5250.AIDEnter)

	step("Main Menu")
	screentest.RowHas(t, term, 20, "Welcome, Demo User.")
	screentest.RowHas(t, term, 0, "DEMO")
	screentest.TypeAt(t, term, 19, 8, "7")
	screentest.Press(t, term, go5250.AIDEnter)
	step("Option 7 is not on the menu.")
	screentest.TypeAt(t, term, 19, 8, "1")
	screentest.Press(t, term, go5250.AIDEnter)

	step("Enter an Order")
	screentest.RowHas(t, term, 5, itemPlaceholder)
	screentest.TypeAt(t, term, 4, 22, "ACME Corp")
	screentest.TypeAt(t, term, 6, 22, "12")
	screentest.Press(t, term, go5250.AIDEnter)

	// MustChange: the item still holds the placeholder.
	step("Choose an item code.")
	screentest.RowHas(t, term, 4, "ACME Corp") // input survives the error
	retype(5, 22, "A100")
	retype(6, 22, "1.5")
	screentest.Press(t, term, go5250.AIDEnter)

	// IsInteger on the quantity.
	step("Quantity must be a whole number.")
	retype(6, 22, "5000")
	screentest.Press(t, term, go5250.AIDEnter)

	// A business rule, carried back through orderForm.Err.
	step("Quantity must be between 1 and 999.")
	screentest.RowHas(t, term, 5, "A100")
	screentest.RowHas(t, term, 6, "5000")

	// Help and back: the form comes back as it was.
	screentest.Press(t, term, go5250.AIDPF1)
	step("Order Entry Help")
	screentest.Press(t, term, go5250.AIDEnter)
	step("Enter an Order")
	screentest.RowHas(t, term, 4, "ACME Corp")
	screentest.RowHas(t, term, 5, "A100")

	// Clear redraws the screen.
	screentest.Press(t, term, go5250.AIDClear)
	step("Enter an Order")

	retype(6, 22, "5")
	screentest.Press(t, term, go5250.AIDEnter)
	step("Order 1001 saved: 5 x A100 for ACME Corp.")

	screentest.TypeAt(t, term, 19, 8, "2")
	screentest.Press(t, term, go5250.AIDEnter)
	step("Work with My Orders")
	screentest.WaitText(t, term, "1001")
	screentest.Press(t, term, go5250.AIDPF12)
	step("Main Menu")

	screentest.TypeAt(t, term, 19, 8, "1")
	screentest.Press(t, term, go5250.AIDEnter)
	step("Enter an Order")
	screentest.Press(t, term, go5250.AIDPF12)
	step("Order entry cancelled.")

	screentest.Press(t, term, go5250.AIDPF3)
	screentest.WaitText(t, term, "You have been signed off.")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(screentest.WaitTime):
		t.Fatal("handler did not return after F3")
	}
}
