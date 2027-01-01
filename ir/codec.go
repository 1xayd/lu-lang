package ir

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
)

var (
	bcMagic   = []byte{'L', 'U', 'B', 'C'}
	bcVersion = uint16(6)
)

func Encode(w io.Writer, p *Program) error {
	bw := bufio.NewWriter(w)
	if _, err := bw.Write(bcMagic); err != nil {
		return err
	}
	if err := binary.Write(bw, binary.LittleEndian, bcVersion); err != nil {
		return err
	}
	src := []byte(p.Source)
	if err := binary.Write(bw, binary.LittleEndian, uint32(len(src))); err != nil {
		return err
	}
	if _, err := bw.Write(src); err != nil {
		return err
	}
	return bw.Flush()
}

func Decode(r io.Reader) (*Program, error) {
	br := bufio.NewReader(r)
	m := make([]byte, len(bcMagic))
	if _, err := io.ReadFull(br, m); err != nil {
		return nil, err
	}
	for i := range bcMagic {
		if m[i] != bcMagic[i] {
			return nil, errors.New("invalid bytecode (bad magic)")
		}
	}
	var ver uint16
	if err := binary.Read(br, binary.LittleEndian, &ver); err != nil {
		return nil, err
	}
	if ver != bcVersion {
		return nil, errors.New("unsupported bytecode version")
	}
	var n uint32
	if err := binary.Read(br, binary.LittleEndian, &n); err != nil {
		return nil, err
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(br, b); err != nil {
		return nil, err
	}
	return &Program{Source: string(b)}, nil
}
