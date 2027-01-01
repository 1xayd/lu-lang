package assembler

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

func alignUp(x, a int) int {
	if x%a == 0 {
		return x
	}
	return x + (a - x%a)
}

// BuildPE64 builds a minimal PE32+ executable with one RWX section that holds
// code, initialized data and zero-initialized BSS (bssSize bytes, not stored
// in the file).
func BuildPE64(text []byte, entryOff uint32, importRVA uint32, importSize uint32, bssSize uint32) ([]byte, error) {
	const (
		fileAlign = 0x200
		secAlign  = 0x1000

		imageBase = 0x140000000

		dosStubSize = 0x80
		peSigSize   = 4
		coffSize    = 20
		optSize     = 240
		secHdrSize  = 40

		sectionVA = 0x1000
	)

	headersSize := alignUp(dosStubSize+peSigSize+coffSize+optSize+secHdrSize, fileAlign)
	virtTextSize := len(text) + int(bssSize)
	rawTextSize := alignUp(len(text), fileAlign)
	sizeOfImage := alignUp(sectionVA+virtTextSize, secAlign)

	buf := bytes.NewBuffer(make([]byte, 0, headersSize+rawTextSize))

	dos := make([]byte, dosStubSize)
	dos[0] = 'M'
	dos[1] = 'Z'
	binary.LittleEndian.PutUint32(dos[0x3C:], uint32(dosStubSize))
	if _, err := buf.Write(dos); err != nil {
		return nil, err
	}

	buf.Write([]byte{'P', 'E', 0, 0})

	coff := make([]byte, coffSize)
	binary.LittleEndian.PutUint16(coff[0:], 0x8664) // AMD64
	binary.LittleEndian.PutUint16(coff[2:], 1)      // sections
	binary.LittleEndian.PutUint16(coff[16:], optSize)
	binary.LittleEndian.PutUint16(coff[18:], 0x0002|0x0020)
	buf.Write(coff)

	opt := make([]byte, optSize)
	binary.LittleEndian.PutUint16(opt[0x00:], 0x20B)
	binary.LittleEndian.PutUint32(opt[0x04:], uint32(rawTextSize))
	binary.LittleEndian.PutUint32(opt[0x08:], uint32(rawTextSize))
	binary.LittleEndian.PutUint32(opt[0x10:], sectionVA+entryOff)
	binary.LittleEndian.PutUint32(opt[0x14:], sectionVA)
	binary.LittleEndian.PutUint64(opt[0x18:], imageBase)
	binary.LittleEndian.PutUint32(opt[0x20:], secAlign)
	binary.LittleEndian.PutUint32(opt[0x24:], fileAlign)
	binary.LittleEndian.PutUint16(opt[0x28:], 6)
	binary.LittleEndian.PutUint16(opt[0x30:], 6)
	binary.LittleEndian.PutUint32(opt[0x38:], uint32(sizeOfImage))
	binary.LittleEndian.PutUint32(opt[0x3C:], uint32(headersSize))
	binary.LittleEndian.PutUint16(opt[0x44:], 3) // CUI subsystem
	binary.LittleEndian.PutUint16(opt[0x46:], 0)
	binary.LittleEndian.PutUint64(opt[0x48:], 0x100000) // StackReserve
	binary.LittleEndian.PutUint64(opt[0x50:], 0x1000)   // StackCommit
	binary.LittleEndian.PutUint64(opt[0x58:], 0x100000) // HeapReserve
	binary.LittleEndian.PutUint64(opt[0x60:], 0x1000)   // HeapCommit
	binary.LittleEndian.PutUint32(opt[0x6C:], 16)

	if importRVA != 0 && importSize != 0 {
		binary.LittleEndian.PutUint32(opt[0x78:], importRVA)
		binary.LittleEndian.PutUint32(opt[0x7C:], importSize)
	}

	buf.Write(opt)

	sec := make([]byte, secHdrSize)
	copy(sec[0:8], []byte(".text\x00\x00\x00"))
	binary.LittleEndian.PutUint32(sec[8:], uint32(virtTextSize)) // VirtualSize
	binary.LittleEndian.PutUint32(sec[12:], sectionVA)           // VirtualAddress
	binary.LittleEndian.PutUint32(sec[16:], uint32(rawTextSize)) // SizeOfRawData
	binary.LittleEndian.PutUint32(sec[20:], uint32(headersSize)) // PtrToRawData
	binary.LittleEndian.PutUint32(sec[36:], 0x20|0x40|0x20000000|0x40000000|0x80000000)
	buf.Write(sec)

	if buf.Len() > headersSize {
		return nil, fmt.Errorf("headers exceed headersSize")
	}
	for buf.Len() < headersSize {
		buf.WriteByte(0)
	}

	buf.Write(text)
	for buf.Len() < headersSize+rawTextSize {
		buf.WriteByte(0)
	}

	return buf.Bytes(), nil
}
