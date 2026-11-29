package gateway

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	utls "github.com/refraction-networking/utls"
)

// helloShape is the part of a ClientHello a fingerprint is made of: the
// ciphers offered, the extension order, and what the deciding extensions
// carry. Two hellos with the same shape are the same client to a JA3/JA4
// or header-order gate.
type helloShape struct {
	ciphers  string
	exts     string
	groups   string
	versions string
	alpn     string
	sni      string
}

func (h helloShape) String() string {
	return fmt.Sprintf("ciphers=%s\n  exts=%s\n  groups=%s\n  versions=%s\n  alpn=%s\n  sni=%q",
		h.ciphers, h.exts, h.groups, h.versions, h.alpn, h.sni)
}

func readU16(b []byte) int { return int(b[0])<<8 | int(b[1]) }

// shapeOf parses a ClientHello record (record header included) far enough
// to describe it. It is deliberately tolerant: a malformed tail stops the
// walk rather than failing, so a mismatch shows up as a difference.
func shapeOf(hello []byte) helloShape {
	var h helloShape
	if len(hello) < 9 {
		return h
	}
	b := hello[9:]
	if len(b) < 2+32+1 {
		return h
	}
	b = b[2+32:]
	sid := int(b[0])
	if len(b) < 1+sid+2 {
		return h
	}
	b = b[1+sid:]
	cs := readU16(b)
	if len(b) < 2+cs+1 {
		return h
	}
	var ciphers []string
	for p := b[2 : 2+cs]; len(p) >= 2; p = p[2:] {
		ciphers = append(ciphers, fmt.Sprintf("%#04x", readU16(p)))
	}
	h.ciphers = strings.Join(ciphers, " ")
	b = b[2+cs:]
	comp := int(b[0])
	if len(b) < 1+comp+2 {
		return h
	}
	b = b[1+comp:]
	extLen := readU16(b)
	if len(b) < 2+extLen {
		return h
	}
	b = b[2 : 2+extLen]

	var ids, groups, versions, alpns []string
	for len(b) >= 4 {
		id := readU16(b)
		n := readU16(b[2:])
		if len(b) < 4+n {
			return h
		}
		body := b[4 : 4+n]
		b = b[4+n:]
		ids = append(ids, fmt.Sprintf("%#04x", id))
		switch id {
		case 0x0000:
			h.sni = string(body[5:])
		case 0x000a:
			for p := body[2:]; len(p) >= 2; p = p[2:] {
				groups = append(groups, fmt.Sprintf("%#04x", readU16(p)))
			}
		case 0x0010:
			for p := body[2:]; len(p) >= 1 && len(p) >= 1+int(p[0]); p = p[1+int(p[0]):] {
				alpns = append(alpns, string(p[1:1+int(p[0])]))
			}
		case 0x002b:
			for p := body[1:]; len(p) >= 2; p = p[2:] {
				versions = append(versions, fmt.Sprintf("%#04x", readU16(p)))
			}
		}
	}
	h.exts = strings.Join(ids, " ")
	h.groups = strings.Join(groups, " ")
	h.versions = strings.Join(versions, " ")
	h.alpn = strings.Join(alpns, ",")
	return h
}

// emitHello builds a ClientHello from spec the way the pipe will, and
// returns the bytes it puts on the wire.
func emitHello(t *testing.T, spec *utls.ClientHelloSpec, sni string) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))

	var got []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(server, hdr); err != nil {
			return
		}
		body := make([]byte, readU16(hdr[3:]))
		if _, err := io.ReadFull(server, body); err != nil {
			return
		}
		got = append(hdr, body...)
		server.Close()
	}()

	u := utls.UClient(client, &utls.Config{
		ServerName:         sni,
		NextProtos:         []string{"http/1.1"},
		InsecureSkipVerify: true,
	}, utls.HelloCustom)
	if err := u.ApplyPreset(spec); err != nil {
		t.Fatalf("ApplyPreset: %v", err)
	}
	_ = u.Handshake() // the far end hangs up once the hello is read
	<-done
	return got
}

// TestCapturedHelloRoundTrips is the guard on the whole TLS story: the
// hello captured from the real client must fingerprint into a spec that
// utls reproduces, extension order and all. SNI is the one intended
// difference — the capture dialed an IP literal, the real client dials a
// name.
func TestCapturedHelloRoundTrips(t *testing.T) {
	raw, err := os.ReadFile("testdata/claude_code_hello.bin")
	if err != nil {
		t.Fatalf("captured hello: %v", err)
	}
	spec, err := claudeHelloSpec()
	if err != nil {
		t.Fatalf("spec: %v", err)
	}
	got := emitHello(t, spec, "api.anthropic.com")
	if len(got) == 0 {
		t.Fatal("utls emitted no hello")
	}

	want := shapeOf(raw)
	have := shapeOf(got)
	t.Logf("captured:\n  %s", want)
	t.Logf("utls:\n  %s", have)

	if have.sni != "api.anthropic.com" {
		t.Errorf("utls did not add SNI: %q", have.sni)
	}
	// SNI is the one intended difference: prepended, everything else in
	// the same order.
	if wantExts := "0x0000 " + want.exts; have.exts != wantExts {
		t.Errorf("extension order with SNI:\n got %s\nwant %s", have.exts, wantExts)
	}
	have.sni, want.sni = "", ""
	have.exts, want.exts = "", ""
	if want != have {
		t.Fatalf("utls does not reproduce the captured hello")
	}
	if bytes.Equal(raw[9+2+32:], got[9+2+32:]) {
		t.Log("byte-identical past the random (unexpected but welcome)")
	}
}

// TestCapturedHelloIsOneRecord pins the assumption the capture harness
// makes: the whole ClientHello arrives in the first TLS record.
func TestCapturedHelloIsOneRecord(t *testing.T) {
	for _, name := range []string{"claude_code_hello.bin", "codex_hello.bin"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + name)
			if err != nil {
				t.Fatalf("captured hello: %v", err)
			}
			if raw[0] != 0x16 {
				t.Fatalf("first record is %#x, not a handshake", raw[0])
			}
			if n := readU16(raw[3:]); n != len(raw)-5 {
				t.Fatalf("record body %d, captured %d", n, len(raw)-5)
			}
			if hs := int(raw[6])<<16 | int(raw[7])<<8 | int(raw[8]); hs != len(raw)-9 {
				t.Fatalf("handshake length %d, captured %d", hs, len(raw)-9)
			}
		})
	}
}
