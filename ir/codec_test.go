package ir

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"lu/ast"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	p := FromSource("print(1)\n")
	var buf bytes.Buffer
	if err := Encode(&buf, p); err != nil {
		t.Fatal(err)
	}
	got, err := Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != p.Source {
		t.Fatalf("roundtrip mismatch: %q != %q", got.Source, p.Source)
	}
}

func TestDecodeMalformed(t *testing.T) {
	header := func(n uint32, extra []byte) []byte {
		var b bytes.Buffer
		b.Write(bcMagic)
		_ = binary.Write(&b, binary.LittleEndian, bcVersion)
		_ = binary.Write(&b, binary.LittleEndian, n)
		b.Write(extra)
		return b.Bytes()
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"huge-length-no-payload", header(0xFFFFFFFF, nil), "truncated payload"},
		{"truncated", header(10, []byte("abc")), "truncated payload"},
		{"trailing", header(3, []byte("abcd")), "trailing bytes"},
		{"bad-magic", []byte("XXXX\x06\x00\x00\x00\x00\x00\x00\x00"), "bad magic"},
		{"bad-version", []byte("LUBC\xff\xff\x00\x00\x00\x00\x00"), "unsupported bytecode version"},
		{"empty", nil, "EOF"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Decode(bytes.NewReader(tc.data))
			if err == nil {
				t.Fatalf("expected error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestFromASTReportsUnsupported(t *testing.T) {
	if _, err := FromAST(&ast.Program{}); err == nil {
		t.Fatal("FromAST should return an explicit unsupported error")
	}
}
