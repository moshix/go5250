package main

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/moshix/go5250"
)

// orderForm is the content of the order entry screen. It travels from the
// menu (empty), back to the order screen itself after a business error
// (with the operator's input and the message), and through the help screen
// and back.
type orderForm struct {
	Customer string
	Item     string // "" means not chosen yet
	Quantity string
	Note     string
	Err      string
}

const (
	fCustomer = "customer"
	fItem     = "item"
	fQuantity = "quantity"
	fNote     = "note"
)

// itemPlaceholder is shown in the item field until the operator picks
// one. MustChange on the field rejects the screen while it is still there.
const itemPlaceholder = "*SELECT"

var orderScreen = go5250.Screen{
	{Row: 0, Col: 2, Content: "ORDENT"},
	{Row: 0, Col: 33, Intense: true, Content: "Enter an Order"},
	{Row: 2, Col: 2, Content: "Type the order details, then press Enter."},

	{Row: 4, Col: 2, Content: "Customer . . . . ."},
	{Row: 4, Col: 21, Name: fCustomer, Write: true, Length: 30,
		Highlighting: go5250.Underscore},

	{Row: 5, Col: 2, Content: "Item code  . . . ."},
	{Row: 5, Col: 21, Name: fItem, Write: true, Length: 8, Uppercase: true,
		Content: itemPlaceholder, Highlighting: go5250.Underscore},
	{Row: 5, Col: 31, Content: "A100, B200 or C300"},

	{Row: 6, Col: 2, Content: "Quantity . . . . ."},
	{Row: 6, Col: 21, Name: fQuantity, Write: true, Length: 5,
		NumericOnly: true, Highlighting: go5250.Underscore},
	{Row: 6, Col: 31, Content: "1-999"},

	{Row: 7, Col: 2, Content: "Note . . . . . . ."},
	{Row: 7, Col: 21, Name: fNote, Write: true, Length: 50,
		Highlighting: go5250.Underscore},

	{Row: 21, Col: 1, Name: fErr, Color: go5250.Red},
	{Row: 22, Col: 1, Content: "F1=Help   F3=Exit   F12=Cancel"},
}

// orderRules returns the rules for the order screen. MustChange compares
// the item with the value the screen was shown with, so it is only used
// while the field still holds the placeholder: when the screen comes back
// with an error about the quantity, the item the operator already chose
// must not be rejected for being "unchanged".
func orderRules(f orderForm) go5250.Rules {
	rules := go5250.Rules{
		fCustomer: {Validator: go5250.NonBlank,
			ErrorText: "Type the customer name."},
		fQuantity: {Validator: go5250.IsInteger,
			ErrorText: "Quantity must be a whole number."},
	}
	if f.Item == "" {
		rules[fItem] = go5250.FieldRules{MustChange: true,
			ErrorText: "Choose an item code."}
	}
	return rules
}

var orderHelp = helpPage{
	Title: "Order Entry Help",
	Lines: []string{
		"Customer   Who the order is for. Required.",
		"Item code  One of A100, B200 or C300.",
		"Quantity   How many, 1 to 999.",
		"Note       Anything you like, optional.",
		"",
		"Enter saves the order. F12 cancels it and returns to the menu.",
		"What you typed is kept while you read this help.",
	},
}

func orderValues(f orderForm, cp go5250.Codepage) map[string]string {
	v := map[string]string{
		fCustomer: f.Customer,
		fQuantity: f.Quantity,
		fNote:     f.Note,
		fErr:      fit(cp, f.Err, msgWidth),
	}
	// Leave the placeholder (the field's Content) alone until an item was
	// chosen.
	if f.Item != "" {
		v[fItem] = f.Item
	}
	return v
}

// formFrom collects the operator's input from a response.
func formFrom(v map[string]string) orderForm {
	f := orderForm{
		Customer: v[fCustomer],
		Item:     v[fItem],
		Quantity: v[fQuantity],
		Note:     v[fNote],
	}
	if f.Item == itemPlaceholder {
		f.Item = ""
	}
	return f
}

// orderEntry is the data entry screen. data is an orderForm.
func (s *session) orderEntry(conn net.Conn, dev go5250.DevInfo,
	data any) (go5250.Tx, any, error) {

	f, _ := data.(orderForm)
	resp, err := go5250.HandleScreen(orderScreen, orderRules(f),
		orderValues(f, dev.Codepage()), []go5250.AID{go5250.AIDEnter},
		[]go5250.AID{go5250.AIDPF1, go5250.AIDPF3, go5250.AIDPF12,
			go5250.AIDClear},
		fErr, 4, 22, conn, dev.Codepage())
	if err != nil {
		return nil, nil, err
	}

	switch resp.AID {
	case go5250.AIDPF3:
		return s.signoff, nil, nil
	case go5250.AIDPF12:
		return s.menu, menuData{Info: "Order entry cancelled."}, nil
	case go5250.AIDClear:
		return s.orderEntry, f, nil
	case go5250.AIDPF1:
		// The help closure hands this form back unchanged, so the
		// operator finds their input where they left it.
		return help(orderHelp, s.orderEntry), formFrom(resp.Values), nil
	}

	// The Rules checked the form's shape; these checks need application
	// knowledge. A failure goes back to this same transaction with the
	// input and a message.
	nf := formFrom(resp.Values)
	item := strings.TrimSpace(nf.Item)
	if _, ok := catalog[item]; !ok {
		nf.Err = fmt.Sprintf("Item %s does not exist.", item)
		nf.Item = "" // back to the placeholder, MustChange applies again
		return s.orderEntry, nf, nil
	}
	qty, _ := strconv.Atoi(nf.Quantity)
	if qty < 1 || qty > 999 {
		nf.Err = "Quantity must be between 1 and 999."
		return s.orderEntry, nf, nil
	}

	o := s.db.addOrder(order{User: s.user.ID, Customer: nf.Customer,
		Item: item, Quantity: qty, Note: nf.Note})
	return s.menu, menuData{Info: fmt.Sprintf("Order %d saved: %d x %s "+
		"for %s.", o.Number, o.Quantity, o.Item, o.Customer)}, nil
}

// Layout of the order list.
const (
	listFirstRow = 5
	listRows     = 15 // rows 5..19
)

func listScreen(orders []order, cp go5250.Codepage) go5250.Screen {
	s := go5250.Screen{
		{Row: 0, Col: 2, Content: "WRKORD"},
		{Row: 0, Col: 31, Intense: true, Content: "Work with My Orders"},
		{Row: 2, Col: 2, Content: "Your orders, newest first."},
		{Row: 4, Col: 1, Color: go5250.White,
			Content: "Order  Item     Qty  Customer"},
	}
	for i, o := range orders {
		if i == listRows {
			break
		}
		// The customer is at most 30 characters, so a line is at most
		// about 55; fit guards it anyway.
		line := fmt.Sprintf("%-6d %-6s %5d  %s", o.Number, o.Item,
			o.Quantity, o.Customer)
		s = append(s, go5250.Field{Row: listFirstRow + i, Col: 1,
			Content: fit(cp, line, msgWidth)})
	}
	if len(orders) == 0 {
		s = append(s, go5250.Field{Row: listFirstRow, Col: 1,
			Content: "(no orders yet)"})
	}
	if len(orders) > listRows {
		s = append(s, go5250.Field{Row: 20, Col: 1, Content: fmt.Sprintf(
			"... and %d older orders not shown.", len(orders)-listRows)})
	}
	s = append(s,
		go5250.Field{Row: 21, Col: 1, Name: fErr, Color: go5250.Red},
		go5250.Field{Row: 22, Col: 1,
			Content: "Enter=Continue   F3=Exit   F12=Cancel"})
	return s
}

// listOrders shows the signed on user's orders. It takes no data.
func (s *session) listOrders(conn net.Conn, dev go5250.DevInfo,
	_ any) (go5250.Tx, any, error) {

	resp, err := go5250.HandleScreen(listScreen(s.db.ordersFor(s.user.ID),
		dev.Codepage()),
		nil, nil, []go5250.AID{go5250.AIDEnter, go5250.AIDPF12},
		[]go5250.AID{go5250.AIDPF3, go5250.AIDClear},
		fErr, 0, 0, conn, dev.Codepage())
	if err != nil {
		return nil, nil, err
	}
	switch resp.AID {
	case go5250.AIDPF3:
		return s.signoff, nil, nil
	case go5250.AIDClear:
		return s.listOrders, nil, nil
	}
	return s.menu, menuData{}, nil
}
