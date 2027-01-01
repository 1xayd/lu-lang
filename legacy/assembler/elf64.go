package assembler

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// BuildELF64 builds a tiny static ELF64 executable containing one RWX PT_LOAD
// segment. bssSize bytes of zero-filled memory are appended after the file
// image (they are not stored in the file).
func BuildELF64(text []byte, entryOff uint64, bssSize uint64) ([]byte, error) {
	const (
		baseVA    = 0x400000
		codeOff   = 0x1000
		ehSize    = 64
		phEntSize = 56
	)

	fileSize := codeOff + len(text)
	memSize := fileSize + int(bssSize)
	buf := bytes.NewBuffer(make([]byte, 0, fileSize))

	// --- ELF header (64 bytes) ---
	eh := make([]byte, ehSize)
	eh[0] = 0x7f
	eh[1] = 'E'
	eh[2] = 'L'
	eh[3] = 'F'
	eh[4] = 2 // ELFCLASS64
	eh[5] = 1 // little endian
	eh[6] = 1 // version
	eh[7] = 0 // System V

	binary.LittleEndian.PutUint16(eh[16:], 2)                       // e_type ET_EXEC
	binary.LittleEndian.PutUint16(eh[18:], 62)                      // e_machine EM_X86_64
	binary.LittleEndian.PutUint32(eh[20:], 1)                       // e_version
	binary.LittleEndian.PutUint64(eh[24:], baseVA+codeOff+entryOff) // e_entry
	binary.LittleEndian.PutUint64(eh[32:], 64)                      // e_phoff
	binary.LittleEndian.PutUint64(eh[40:], 0)                       // e_shoff
	binary.LittleEndian.PutUint32(eh[48:], 0)                       // e_flags
	binary.LittleEndian.PutUint16(eh[52:], ehSize)
	binary.LittleEndian.PutUint16(eh[54:], phEntSize)
	binary.LittleEndian.PutUint16(eh[56:], 1) // e_phnum
	binary.LittleEndian.PutUint16(eh[58:], 0)
	binary.LittleEndian.PutUint16(eh[60:], 0)
	binary.LittleEndian.PutUint16(eh[62:], 0)

	if _, err := buf.Write(eh); err != nil {
		return nil, err
	}

	// --- Program header (single PT_LOAD, RWX) ---
	ph := make([]byte, phEntSize)
	binary.LittleEndian.PutUint32(ph[0:], 1) // PT_LOAD
	binary.LittleEndian.PutUint32(ph[4:], 7) // PF_R | PF_W | PF_X
	binary.LittleEndian.PutUint64(ph[8:], 0) // p_offset
	binary.LittleEndian.PutUint64(ph[16:], baseVA)
	binary.LittleEndian.PutUint64(ph[24:], baseVA)
	binary.LittleEndian.PutUint64(ph[32:], uint64(fileSize)) // p_filesz
	binary.LittleEndian.PutUint64(ph[40:], uint64(memSize))  // p_memsz
	binary.LittleEndian.PutUint64(ph[48:], 0x200000)         // alignment

	if _, err := buf.Write(ph); err != nil {
		return nil, err
	}

	if buf.Len() > codeOff {
		return nil, fmt.Errorf("headers exceed codeOff")
	}
	for buf.Len() < codeOff {
		buf.WriteByte(0)
	}

	if _, err := buf.Write(text); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}
