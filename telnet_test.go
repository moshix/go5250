package go5250

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

// expect reads exactly len(want) bytes from c and compares them.
func expect(t *testing.T, c net.Conn, want []byte) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("reading % x: %v", want, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got  % x\nwant % x", got, want)
	}
}

type negResult struct {
	dev DevInfo
	err error
}

func negotiateAsync(server net.Conn) chan negResult {
	ch := make(chan negResult, 1)
	go func() {
		dev, err := NegotiateTelnet(server)
		ch <- negResult{dev, err}
	}()
	return ch
}

func TestNegotiateGolden(t *testing.T) {
	server, client := pipe(t)
	res := negotiateAsync(server)

	expect(t, client, []byte{0xff, 0xfd, 0x27, 0xff, 0xfd, 0x18})
	client.Write([]byte{0xff, 0xfb, 0x27})
	client.Write([]byte{0xff, 0xfb, 0x18})
	expect(t, client, []byte{0xff, 0xfa, 0x27, 0x01, 0x00, 0x03, 0xff, 0xf0})

	env := []byte{0xff, 0xfa, 0x27, 0x00}
	env = append(env, 0x00)
	env = append(env, "USER\x01BOB"...)
	env = append(env, 0x03)
	env = append(env, "DEVNAME\x01QPADEV0001"...)
	env = append(env, 0x00)
	env = append(env, "CODEPAGE\x01037"...)
	env = append(env, 0x03)
	env = append(env, "IBMX\x01a\x02\x01b"...) // escaped VALUE byte
	env = append(env, 0xff, 0xf0)
	client.Write(env)

	expect(t, client, []byte{0xff, 0xfa, 0x18, 0x01, 0xff, 0xf0})
	client.Write(append([]byte{0xff, 0xfa, 0x18, 0x00},
		append([]byte("ibm-3477-fc"), 0xff, 0xf0)...))
	expect(t, client, []byte{0xff, 0xfd, 0x19, 0xff, 0xfb, 0x19,
		0xff, 0xfd, 0x00, 0xff, 0xfb, 0x00})
	client.Write([]byte{0xff, 0xfb, 0x19, 0xff, 0xfd, 0x19, 0xff, 0xfb,
		0x00, 0xff, 0xfd, 0x00})

	r := <-res
	if r.err != nil {
		t.Fatal(r.err)
	}
	dev := r.dev
	if rows, cols := dev.AltDimensions(); rows != 27 || cols != 132 {
		t.Errorf("dimensions %dx%d", rows, cols)
	}
	if dev.TerminalType() != "IBM-3477-FC" || !dev.SupportsColor() ||
		dev.SupportsDBCS() {
		t.Errorf("type %q color %v dbcs %v", dev.TerminalType(),
			dev.SupportsColor(), dev.SupportsDBCS())
	}
	if dev.DeviceName() != "QPADEV0001" {
		t.Errorf("device name %q", dev.DeviceName())
	}
	if v, ok := dev.Env("USER"); !ok || v != "BOB" {
		t.Errorf("USER %q %v", v, ok)
	}
	if v, _ := dev.Env("IBMX"); v != "a\x01b" {
		t.Errorf("IBMX %q", v)
	}
	if dev.Codepage() == nil || dev.Codepage().ID() != "037" {
		t.Errorf("codepage %v", dev.Codepage())
	}
}

// startFake runs negotiation against a fake terminal.
func startFake(t *testing.T, opt fake5250.Options) (net.Conn,
	*fake5250.Terminal, DevInfo) {

	t.Helper()
	server, client := pipe(t)
	if opt.Codec == nil {
		opt.Codec = Codepage037().(fake5250.Codec)
	}
	term := fake5250.New(client, opt)
	dev, err := NegotiateTelnet(server)
	if err != nil {
		t.Fatalf("negotiate: %v", err)
	}
	return server, term, dev
}

// The fake answers every DO and WILL, acknowledgements included. The host
// must not acknowledge those answers, or both sides loop.
func TestNegotiateNoLoop(t *testing.T) {
	_, term, dev := startFake(t, fake5250.Options{
		TermType: "IBM-3179-2",
		Env: []fake5250.EnvVar{{Name: "DEVNAME", Value: "DSP01"},
			{Name: "CODEPAGE", Value: "273"}},
	})
	time.Sleep(50 * time.Millisecond)
	// DO NEW-ENVIRON, DO TTYPE, DO EOR, WILL EOR, DO BINARY, WILL BINARY.
	if n := term.TelnetCommands(); n != 6 {
		t.Fatalf("host sent %d telnet commands, want 6", n)
	}
	if r, c := dev.AltDimensions(); r != 24 || c != 80 {
		t.Errorf("dimensions %dx%d", r, c)
	}
	if dev.Codepage() == nil || dev.Codepage().ID() != "273" {
		t.Errorf("codepage %v", dev.Codepage())
	}
	if dev.DeviceName() != "DSP01" {
		t.Errorf("devname %q", dev.DeviceName())
	}
}

func TestNegotiateWontNewEnviron(t *testing.T) {
	_, _, dev := startFake(t, fake5250.Options{TermType: "IBM-5555-C01",
		RefuseNewEnviron: true})
	if !dev.SupportsDBCS() {
		t.Error("5555 should be DBCS")
	}
	if cp := dev.Codepage(); cp == nil || cp.ID() != "930" {
		t.Errorf("default DBCS codepage %v", cp)
	}
	if _, ok := dev.Env("USER"); ok {
		t.Error("unexpected env")
	}
}

func TestNegotiateRejectsPrinter(t *testing.T) {
	for _, tt := range []string{"IBM-3812-1", "IBM-5553-B01", "VT100"} {
		server, client := pipe(t)
		fake5250.New(client, fake5250.Options{TermType: tt,
			Codec: Codepage037().(fake5250.Codec)})
		if _, err := NegotiateTelnet(server); !errors.Is(err,
			ErrUnknownTerminal) {
			t.Errorf("%s: got %v", tt, err)
		}
	}
}

func TestNegotiateTimeout(t *testing.T) {
	old := negotiateTimeout
	negotiateTimeout = 50 * time.Millisecond
	defer func() { negotiateTimeout = old }()

	server, client := pipe(t)
	go io.Copy(io.Discard, client) // reads but never answers
	if _, err := NegotiateTelnet(server); !errors.Is(err, ErrNo5250) {
		t.Fatalf("got %v", err)
	}
}

func TestNegotiateRefusedEOR(t *testing.T) {
	server, client := pipe(t)
	res := negotiateAsync(server)
	expect(t, client, []byte{0xff, 0xfd, 0x27, 0xff, 0xfd, 0x18})
	client.Write([]byte{0xff, 0xfc, 0x27, 0xff, 0xfb, 0x18})
	expect(t, client, []byte{0xff, 0xfa, 0x18, 0x01, 0xff, 0xf0})
	client.Write(append([]byte{0xff, 0xfa, 0x18, 0x00},
		append([]byte("IBM-3179-2"), 0xff, 0xf0)...))
	expect(t, client, []byte{0xff, 0xfd, 0x19, 0xff, 0xfb, 0x19,
		0xff, 0xfd, 0x00, 0xff, 0xfb, 0x00})
	client.Write([]byte{0xff, 0xfc, 0x19, 0xff, 0xfe, 0x19, 0xff, 0xfb,
		0x00, 0xff, 0xfd, 0x00})
	if r := <-res; !errors.Is(r.err, ErrNo5250) {
		t.Fatalf("got %v", r.err)
	}
}

func TestUnNegotiate(t *testing.T) {
	server, client := pipe(t)
	stateFor(server)
	done := make(chan error, 1)
	go func() { done <- UnNegotiateTelnet(server, 20*time.Millisecond) }()
	expect(t, client, []byte{0xff, 0xfc, 0x19, 0xff, 0xfc, 0x00, 0xff, 0xfe,
		0x00, 0xff, 0xfe, 0x19, 0xff, 0xfe, 0x18, 0xff, 0xfe, 0x27})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, ok := connStates.Load(server); ok {
		t.Fatal("state not dropped")
	}
}

func TestParseEnvironTags(t *testing.T) {
	m := map[string]string{}
	parseEnviron([]byte("\x00USER\x01X\x03KBDTYPE\x01USB\x00EMPTY"), m)
	if m["USER"] != "X" || m["KBDTYPE"] != "USB" {
		t.Fatalf("%v", m)
	}
	if v, ok := m["EMPTY"]; !ok || v != "" {
		t.Fatalf("EMPTY %q %v", v, ok)
	}
}
