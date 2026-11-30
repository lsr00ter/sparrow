package gateway

import (
	_ "embed"
	"fmt"

	utls "github.com/refraction-networking/utls"
)

// as-sent TLS: the hello the pipe opens with, taken from a capture.
//
// A relay can fingerprint the ClientHello, and Go's own is the loudest tell of
// all: its cipher order, its extensions and its GREASE pattern belong to no
// browser and no agent. The two captures in testdata are the hellos Claude
// Code and Codex send; the pipe rebuilds one per connection.

//go:embed testdata/claude_code_hello.bin
var claudeHelloBin []byte

//go:embed testdata/codex_hello.bin
var codexHelloBin []byte

// claudeHelloSpec is the hello Claude Code opens with.
func claudeHelloSpec() (*utls.ClientHelloSpec, error) {
	return helloSpecFrom(claudeHelloBin)
}

// codexHelloSpec is the hello Codex opens with.
func codexHelloSpec() (*utls.ClientHelloSpec, error) {
	return helloSpecFrom(codexHelloBin)
}

// helloSpecFrom rebuilds a ClientHelloSpec from a captured record. The capture
// is the whole TLS record -- record header, handshake header and all -- which
// is the form utls's fingerprinter reads.
func helloSpecFrom(bin []byte) (*utls.ClientHelloSpec, error) {
	if len(bin) < 9 {
		return nil, fmt.Errorf("as-sent: hello capture too short (%d bytes)", len(bin))
	}
	fp := &utls.Fingerprinter{AllowBluntMimicry: true}
	spec, err := fp.RawClientHello(bin)
	if err != nil {
		return nil, fmt.Errorf("as-sent: hello capture: %w", err)
	}
	return withSNI(spec), nil
}

// withSNI is spec with a server_name extension in front when it has none.
//
// Both captures were taken against an IP literal, so neither carries SNI, and
// utls does not add one to a custom spec: ApplyPreset fills the name into an
// SNIExtension that is already there and leaves a spec without one without
// one. A hello sent to a name with no SNI gets the vendor's default
// certificate, which is not the one the handshake verifies against. In front
// is where every client utls knows puts it.
func withSNI(spec *utls.ClientHelloSpec) *utls.ClientHelloSpec {
	for _, ext := range spec.Extensions {
		if _, ok := ext.(*utls.SNIExtension); ok {
			return spec
		}
	}
	spec.Extensions = append([]utls.TLSExtension{&utls.SNIExtension{}}, spec.Extensions...)
	return spec
}
