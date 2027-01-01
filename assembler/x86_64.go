package assembler

import (
	"encoding/binary"
	"fmt"
)

type Reg int

const (
	RAX Reg = 0
	RCX Reg = 1
	RDX Reg = 2
	RBX Reg = 3
	RSP Reg = 4
	RBP Reg = 5
	RSI Reg = 6
	RDI Reg = 7

	R8  Reg = 8
	R9  Reg = 9
	R10 Reg = 10
	R11 Reg = 11
	R12 Reg = 12
	R13 Reg = 13
	R14 Reg = 14
	R15 Reg = 15
)

// XMM registers (only the low 64 bits are used; scalar doubles).
type XmmReg int

const (
	XMM0  XmmReg = 0
	XMM1  XmmReg = 1
	XMM2  XmmReg = 2
	XMM3  XmmReg = 3
	XMM4  XmmReg = 4
	XMM5  XmmReg = 5
	XMM6  XmmReg = 6
	XMM7  XmmReg = 7
	XMM8  XmmReg = 8
	XMM9  XmmReg = 9
	XMM10 XmmReg = 10
	XMM11 XmmReg = 11
	XMM12 XmmReg = 12
	XMM13 XmmReg = 13
	XMM14 XmmReg = 14
	XMM15 XmmReg = 15
)

// Condition codes for Jcc / SETcc / CMOVcc (low nibble of 0x0F 0x8x / 0x9x / 0x4x).
type Cond byte

const (
	JO  Cond = 0x0
	JNO Cond = 0x1
	JB  Cond = 0x2
	JAE Cond = 0x3
	JE  Cond = 0x4
	JNE Cond = 0x5
	JBE Cond = 0x6
	JA  Cond = 0x7
	JS  Cond = 0x8
	JNS Cond = 0x9
	JP  Cond = 0xA
	JNP Cond = 0xB
	JL  Cond = 0xC
	JGE Cond = 0xD
	JLE Cond = 0xE
	JG  Cond = 0xF
)

type fixKind int

const (
	fkCallRel32 fixKind = iota
	fkJmpRel32
	fkJccRel32
	fkRipDisp32
)

type fixup struct {
	kind   fixKind
	at     int
	label  int
	addend int32
}

type Builder struct {
	buf       []byte
	labels    map[int]int
	fixups    []fixup
	nextLabel int
}

func NewBuilder() *Builder { return &Builder{labels: map[int]int{}} }

func (b *Builder) Bytes() []byte { return b.buf }
func (b *Builder) Len() int      { return len(b.buf) }

func (b *Builder) NewLabel() int {
	id := b.nextLabel
	b.nextLabel++
	return id
}

func (b *Builder) PlaceLabel(id int) { b.labels[id] = len(b.buf) }

func (b *Builder) LabelOffset(id int) (int, bool) {
	v, ok := b.labels[id]
	return v, ok
}

func (b *Builder) MustLabelOffset(id int) int {
	v, ok := b.labels[id]
	if !ok {
		panic(fmt.Sprintf("assembler: unresolved label %d", id))
	}
	return v
}

func (b *Builder) PadAlign(n int, pad byte) {
	if n <= 1 {
		return
	}
	for len(b.buf)%n != 0 {
		b.buf = append(b.buf, pad)
	}
}

func (b *Builder) Raw(bs ...byte) { b.buf = append(b.buf, bs...) }

func (b *Builder) RawU16(x uint16) {
	var t [2]byte
	binary.LittleEndian.PutUint16(t[:], x)
	b.Raw(t[:]...)
}
func (b *Builder) RawU32(x uint32) {
	var t [4]byte
	binary.LittleEndian.PutUint32(t[:], x)
	b.Raw(t[:]...)
}
func (b *Builder) RawU64(x uint64) {
	var t [8]byte
	binary.LittleEndian.PutUint64(t[:], x)
	b.Raw(t[:]...)
}

func (b *Builder) PatchU32(at int, v uint32) {
	binary.LittleEndian.PutUint32(b.buf[at:at+4], v)
}

func (b *Builder) Resolve() error {
	for _, f := range b.fixups {
		target, ok := b.labels[f.label]
		if !ok {
			return fmt.Errorf("unresolved label %d", f.label)
		}
		disp := int32(target) + f.addend - int32(f.at+4)
		binary.LittleEndian.PutUint32(b.buf[f.at:f.at+4], uint32(disp))
	}
	return nil
}

// ---------------- low-level encoding ----------------

func modrm(mod, reg, rm byte) byte { return (mod << 6) | ((reg & 7) << 3) | (rm & 7) }

func rexBits(w bool, r, x, bb int) byte {
	p := byte(0x40)
	if w {
		p |= 0x08
	}
	if (r & 8) != 0 {
		p |= 0x04
	}
	if (x & 8) != 0 {
		p |= 0x02
	}
	if (bb & 8) != 0 {
		p |= 0x01
	}
	return p
}

func (b *Builder) emit(bs ...byte) { b.buf = append(b.buf, bs...) }

// emitREX emits REX if needed (or forced).
func (b *Builder) emitREX(w bool, r, x, bb int, force bool) {
	p := rexBits(w, r, x, bb)
	if p != 0x40 || force {
		b.emit(p)
	}
}

// emitMemModRM emits ModRM+SIB+disp for [base + disp] (no index).
func (b *Builder) emitMemModRM(regField int, base Reg, disp int32, forceREX bool) {
	low := int(base) & 7
	mod := byte(0)
	if disp == 0 && low != 5 { // rbp/r13 require disp
		mod = 0
	} else if disp >= -128 && disp <= 127 {
		mod = 1
	} else {
		mod = 2
	}
	b.emit(modrm(mod, byte(regField), byte(low)))
	if low == 4 { // rsp/r12 needs SIB
		b.emit(0x24)
	}
	if mod == 1 {
		b.emit(byte(int8(disp)))
	} else if mod == 2 {
		b.RawU32(uint32(disp))
	}
	_ = forceREX
}

// emitMemIdxModRM emits ModRM+SIB+disp for [base + idx*scale + disp].
func (b *Builder) emitMemIdxModRM(regField int, base Reg, idx Reg, scale int, disp int32) {
	if idx == RSP {
		panic("assembler: RSP cannot be an index register")
	}
	ss := byte(0)
	switch scale {
	case 1:
		ss = 0
	case 2:
		ss = 1
	case 4:
		ss = 2
	case 8:
		ss = 3
	default:
		panic("assembler: bad scale")
	}
	lowBase := int(base) & 7
	mod := byte(0)
	if disp == 0 && lowBase != 5 {
		mod = 0
	} else if disp >= -128 && disp <= 127 {
		mod = 1
	} else {
		mod = 2
	}
	b.emit(modrm(mod, byte(regField), 4))
	b.emit((ss << 6) | (byte(int(idx)&7) << 3) | byte(lowBase))
	if mod == 1 {
		b.emit(byte(int8(disp)))
	} else if mod == 2 {
		b.RawU32(uint32(disp))
	}
}

func (b *Builder) rexForMem(w bool, regField int, base Reg, idx int, force bool) {
	x := 0
	if idx >= 0 {
		x = idx
	}
	b.emitREX(w, regField, x, int(base), force)
}

// ---------------- basic instructions ----------------

func (b *Builder) Ret()     { b.emit(0xC3) }
func (b *Builder) Syscall() { b.emit(0x0F, 0x05) }
func (b *Builder) Nop()     { b.emit(0x90) }
func (b *Builder) Int3()    { b.emit(0xCC) }
func (b *Builder) Ud2()     { b.emit(0x0F, 0x0B) }

func (b *Builder) PushReg(r Reg) {
	if r <= 7 {
		b.emit(byte(0x50 + r))
	} else {
		b.emit(0x41, byte(0x50+(r-8)))
	}
}
func (b *Builder) PopReg(r Reg) {
	if r <= 7 {
		b.emit(byte(0x58 + r))
	} else {
		b.emit(0x41, byte(0x58+(r-8)))
	}
}

func (b *Builder) PushRBP() { b.PushReg(RBP) }
func (b *Builder) Leave() {
	b.MovRR(RSP, RBP)
	b.PopReg(RBP)
}

func (b *Builder) MovRR(dst, src Reg) {
	b.emitREX(true, int(src), 0, int(dst), false)
	b.emit(0x89)
	b.emit(modrm(3, byte(int(src)), byte(int(dst))))
}

func (b *Builder) MovRegImm64(dst Reg, imm int64) {
	b.emitREX(true, 0, 0, int(dst), false)
	b.emit(byte(0xB8 + (int(dst) & 7)))
	b.RawU64(uint64(imm))
}

func (b *Builder) MovRegImm32(dst Reg, imm uint32) {
	b.emitREX(false, 0, 0, int(dst), false)
	b.emit(byte(0xB8 + (int(dst) & 7)))
	b.RawU32(imm)
}

func (b *Builder) XorReg32(dst, src Reg) {
	b.emitREX(false, int(src), 0, int(dst), false)
	b.emit(0x31)
	b.emit(modrm(3, byte(int(src)), byte(int(dst))))
}

func (b *Builder) SubRSP(imm int) {
	if imm <= 127 {
		b.emit(0x48, 0x83, 0xEC, byte(imm))
	} else {
		b.emit(0x48, 0x81, 0xEC)
		b.RawU32(uint32(imm))
	}
}

func (b *Builder) AddRSP(imm int) {
	if imm <= 127 {
		b.emit(0x48, 0x83, 0xC4, byte(imm))
	} else {
		b.emit(0x48, 0x81, 0xC4)
		b.RawU32(uint32(imm))
	}
}

// SubRSPPatch reserves an imm32 sub and returns the patch offset.
func (b *Builder) SubRSPPatch() int {
	b.emit(0x48, 0x81, 0xEC)
	at := len(b.buf)
	b.RawU32(0)
	return at
}

// rbp-relative legacy helpers
func (b *Builder) MovRegFromRBPDisp(dst Reg, disp8 int8) {
	b.emitREX(true, int(dst), 0, int(RBP), false)
	b.emit(0x8B)
	b.emit(modrm(1, byte(int(dst)), byte(int(RBP)&7)))
	b.emit(byte(disp8))
}
func (b *Builder) MovRBPDispFromReg(disp8 int8, src Reg) {
	b.emitREX(true, int(src), 0, int(RBP), false)
	b.emit(0x89)
	b.emit(modrm(1, byte(int(src)), byte(int(RBP)&7)))
	b.emit(byte(disp8))
}
func (b *Builder) LeaRBPDisp(dst Reg, disp8 int8) {
	b.emitREX(true, int(dst), 0, int(RBP), false)
	b.emit(0x8D)
	b.emit(modrm(1, byte(int(dst)), byte(int(RBP)&7)))
	b.emit(byte(disp8))
}
func (b *Builder) MovByteRBPDispImm8(disp8 int8, imm8 byte) {
	b.emit(0xC6)
	b.emit(modrm(1, 0, byte(int(RBP)&7)))
	b.emit(byte(disp8))
	b.emit(imm8)
}

// Generic memory loads/stores using [base+disp].
func (b *Builder) MovRegFromBaseDisp(dst Reg, base Reg, disp int32) {
	b.emitREX(true, int(dst), 0, int(base), false)
	b.emit(0x8B)
	b.emitMemModRM(int(dst), base, disp, false)
}
func (b *Builder) MovRegFromBaseDisp32(dst Reg, base Reg, disp32 int32) {
	b.MovRegFromBaseDisp(dst, base, disp32)
}

func (b *Builder) MovBaseDispFromReg(base Reg, disp int32, src Reg) {
	b.emitREX(true, int(src), 0, int(base), false)
	b.emit(0x89)
	b.emitMemModRM(int(src), base, disp, false)
}
func (b *Builder) MovBaseDisp32FromReg(base Reg, disp32 int32, src Reg) {
	b.MovBaseDispFromReg(base, disp32, src)
}

// [base + idx*scale + disp]
func (b *Builder) MovRegFromBaseIdx(dst Reg, base Reg, idx Reg, scale int, disp int32) {
	b.emitREX(true, int(dst), int(idx), int(base), false)
	b.emit(0x8B)
	b.emitMemIdxModRM(int(dst), base, idx, scale, disp)
}
func (b *Builder) MovBaseIdxFromReg(base Reg, idx Reg, scale int, disp int32, src Reg) {
	b.emitREX(true, int(src), int(idx), int(base), false)
	b.emit(0x89)
	b.emitMemIdxModRM(int(src), base, idx, scale, disp)
}
func (b *Builder) LeaRegBaseIdx(dst Reg, base Reg, idx Reg, scale int, disp int32) {
	b.emitREX(true, int(dst), int(idx), int(base), false)
	b.emit(0x8D)
	b.emitMemIdxModRM(int(dst), base, idx, scale, disp)
}
func (b *Builder) LeaRegBaseDisp(dst Reg, base Reg, disp int32) {
	b.emitREX(true, int(dst), 0, int(base), false)
	b.emit(0x8D)
	b.emitMemModRM(int(dst), base, disp, false)
}

// byte loads/stores
func (b *Builder) MovzxReg32FromByteBaseDisp(dst Reg, base Reg, disp int32) {
	b.emitREX(false, int(dst), 0, int(base), false)
	b.emit(0x0F, 0xB6)
	b.emitMemModRM(int(dst), base, disp, false)
}
func (b *Builder) MovByteBaseDispFromReg(base Reg, disp int32, src Reg) {
	force := int(src) >= 4 && int(src) <= 7
	b.emitREX(false, int(src), 0, int(base), force)
	b.emit(0x88)
	b.emitMemModRM(int(src), base, disp, false)
}
func (b *Builder) MovzxReg32FromByteBaseIdx(dst Reg, base Reg, idx Reg, disp int32) {
	b.emitREX(false, int(dst), int(idx), int(base), false)
	b.emit(0x0F, 0xB6)
	b.emitMemIdxModRM(int(dst), base, idx, 1, disp)
}
func (b *Builder) MovByteBaseIdxFromReg(base Reg, idx Reg, disp int32, src Reg) {
	force := int(src) >= 4 && int(src) <= 7
	b.emitREX(false, int(src), int(idx), int(base), force)
	b.emit(0x88)
	b.emitMemIdxModRM(int(src), base, idx, 1, disp)
}
func (b *Builder) MovByteBaseDispImm8(base Reg, disp int32, imm byte) {
	b.emitREX(false, 0, 0, int(base), false)
	b.emit(0xC6)
	b.emitMemModRM(0, base, disp, false)
	b.emit(imm)
}
func (b *Builder) MovReg8FromBaseDisp(dst Reg, base Reg, disp int32) {
	force := int(dst) >= 4 && int(dst) <= 7
	b.emitREX(false, int(dst), 0, int(base), force)
	b.emit(0x8A)
	b.emitMemModRM(int(dst), base, disp, false)
}
func (b *Builder) MovByteBaseFromReg(base Reg, disp int32, src Reg) {
	force := int(src) >= 4 && int(src) <= 7
	b.emitREX(false, int(src), 0, int(base), force)
	b.emit(0x88)
	b.emitMemModRM(int(src), base, disp, false)
}

// ALU ops reg, reg
type aluOp int

const (
	aluAdd aluOp = iota
	aluOr
	aluAnd
	aluSub
	aluXor
	aluCmp
)

func aluRRCode(op aluOp) byte {
	switch op {
	case aluAdd:
		return 0x01
	case aluOr:
		return 0x09
	case aluAnd:
		return 0x21
	case aluSub:
		return 0x29
	case aluXor:
		return 0x31
	case aluCmp:
		return 0x39
	}
	return 0
}
func aluDigit(op aluOp) byte {
	switch op {
	case aluAdd:
		return 0
	case aluOr:
		return 1
	case aluAnd:
		return 4
	case aluSub:
		return 5
	case aluXor:
		return 6
	case aluCmp:
		return 7
	}
	return 0
}

func (b *Builder) aluRR(op aluOp, dst, src Reg) {
	b.emitREX(true, int(src), 0, int(dst), false)
	b.emit(aluRRCode(op))
	b.emit(modrm(3, byte(int(src)), byte(int(dst))))
}

func (b *Builder) AddRR(dst, src Reg)     { b.aluRR(aluAdd, dst, src) }
func (b *Builder) SubRR(dst, src Reg)     { b.aluRR(aluSub, dst, src) }
func (b *Builder) AndRR(dst, src Reg)     { b.aluRR(aluAnd, dst, src) }
func (b *Builder) OrRR(dst, src Reg)      { b.aluRR(aluOr, dst, src) }
func (b *Builder) XorRR(dst, src Reg)     { b.aluRR(aluXor, dst, src) }
func (b *Builder) CmpRR(a, breg Reg)      { b.aluRR(aluCmp, a, breg) }

func (b *Builder) IMulRR(dst, src Reg) {
	b.emitREX(true, int(dst), 0, int(src), false)
	b.emit(0x0F, 0xAF)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}

func (b *Builder) Cqo() { b.emit(0x48, 0x99) }
func (b *Builder) Cdq() { b.emit(0x99) }

func (b *Builder) IDivR(src Reg) {
	b.emitREX(true, 7, 0, int(src), false)
	b.emit(0xF7)
	b.emit(modrm(3, 7, byte(int(src))))
}
func (b *Builder) DivR(src Reg) {
	b.emitREX(true, 6, 0, int(src), false)
	b.emit(0xF7)
	b.emit(modrm(3, 6, byte(int(src))))
}
func (b *Builder) NegR(r Reg) {
	b.emitREX(true, 3, 0, int(r), false)
	b.emit(0xF7)
	b.emit(modrm(3, 3, byte(int(r))))
}
func (b *Builder) NotR(r Reg) {
	b.emitREX(true, 2, 0, int(r), false)
	b.emit(0xF7)
	b.emit(modrm(3, 2, byte(int(r))))
}
func (b *Builder) IncR(r Reg) {
	b.emitREX(true, 0, 0, int(r), false)
	b.emit(0xFF)
	b.emit(modrm(3, 0, byte(int(r))))
}
func (b *Builder) DecR(r Reg) {
	b.emitREX(true, 1, 0, int(r), false)
	b.emit(0xFF)
	b.emit(modrm(3, 1, byte(int(r))))
}

func (b *Builder) TestRR(r Reg) { b.TestRR2(r, r) }
func (b *Builder) TestRR2(a, breg Reg) {
	b.emitREX(true, int(breg), 0, int(a), false)
	b.emit(0x85)
	b.emit(modrm(3, byte(int(breg)), byte(int(a))))
}

// ALU reg, imm (sign-extended)
func (b *Builder) aluImm(op aluOp, r Reg, imm int64) bool {
	digit := aluDigit(op)
	if imm >= -128 && imm <= 127 {
		b.emitREX(true, 0, 0, int(r), false)
		b.emit(0x83)
		b.emit(modrm(3, digit, byte(int(r))))
		b.emit(byte(int8(imm)))
		return true
	}
	if imm >= -2147483648 && imm <= 2147483647 {
		b.emitREX(true, 0, 0, int(r), false)
		b.emit(0x81)
		b.emit(modrm(3, digit, byte(int(r))))
		b.RawU32(uint32(int32(imm)))
		return true
	}
	return false
}

func (b *Builder) AddRegImm32(r Reg, imm int64) { b.aluImm(aluAdd, r, imm) }
func (b *Builder) SubRegImm(r Reg, imm int64)   { b.aluImm(aluSub, r, imm) }
func (b *Builder) CmpRegImm(r Reg, imm int64)   { b.aluImm(aluCmp, r, imm) }
func (b *Builder) AndRegImm(r Reg, imm int64)   { b.aluImm(aluAnd, r, imm) }
func (b *Builder) OrRegImm(r Reg, imm int64)    { b.aluImm(aluOr, r, imm) }
func (b *Builder) XorRegImm(r Reg, imm int64)   { b.aluImm(aluXor, r, imm) }

// legacy names
func (b *Builder) CmpRegImm8(r Reg, imm8 byte)  { b.CmpRegImm(r, int64(int8(imm8))) }
func (b *Builder) CmpRegImm32(r Reg, imm uint32) { b.CmpRegImm(r, int64(int32(imm))) }
func (b *Builder) AndRegImm32(r Reg, imm uint32) { b.AndRegImm(r, int64(int32(imm))) }
func (b *Builder) XorRegImm32(r Reg, imm uint32) { b.XorRegImm(r, int64(int32(imm))) }
func (b *Builder) XorRegImm8(r Reg, imm byte)   { b.XorRegImm(r, int64(int8(imm))) }

func (b *Builder) imulImm(r Reg, imm int32) {
	b.emitREX(true, int(r), 0, int(r), false)
	if imm >= -128 && imm <= 127 {
		b.emit(0x6B)
		b.emit(modrm(3, byte(int(r)), byte(int(r))))
		b.emit(byte(int8(imm)))
	} else {
		b.emit(0x69)
		b.emit(modrm(3, byte(int(r)), byte(int(r))))
		b.RawU32(uint32(imm))
	}
}
func (b *Builder) IMulRegImm(r Reg, imm int64) {
	if imm >= -2147483648 && imm <= 2147483647 {
		b.imulImm(r, int32(imm))
		return
	}
	// caller must handle huge immediates
	b.imulImm(r, int32(imm))
}

// shifts
func (b *Builder) shiftImm(digit byte, r Reg, imm byte) {
	b.emitREX(true, 0, 0, int(r), false)
	b.emit(0xC1)
	b.emit(modrm(3, digit, byte(int(r))))
	b.emit(imm)
}
func (b *Builder) ShlRegImm8(r Reg, imm byte) { b.shiftImm(4, r, imm) }
func (b *Builder) ShrRegImm8(r Reg, imm byte) { b.shiftImm(5, r, imm) }
func (b *Builder) SarRegImm8(r Reg, imm byte) { b.shiftImm(7, r, imm) }

func (b *Builder) shiftCL(digit byte, r Reg) {
	b.emitREX(true, 0, 0, int(r), false)
	b.emit(0xD3)
	b.emit(modrm(3, digit, byte(int(r))))
}
func (b *Builder) ShlRegCL(r Reg) { b.shiftCL(4, r) }
func (b *Builder) ShrRegCL(r Reg) { b.shiftCL(5, r) }
func (b *Builder) SarRegCL(r Reg) { b.shiftCL(7, r) }

// setcc / movzx
func (b *Builder) SetccAL(cond Cond) {
	b.emit(0x0F, byte(0x90+byte(cond)), 0xC0)
}
func (b *Builder) MovzxEAXAL() { b.emit(0x0F, 0xB6, 0xC0) }

func (b *Builder) SeteAL()  { b.SetccAL(JE) }
func (b *Builder) SetneAL() { b.SetccAL(JNE) }
func (b *Builder) SetlAL()  { b.SetccAL(JL) }
func (b *Builder) SetleAL() { b.SetccAL(JLE) }
func (b *Builder) SetgAL()  { b.SetccAL(JG) }
func (b *Builder) SetgeAL() { b.SetccAL(JGE) }
func (b *Builder) SetbAL()  { b.SetccAL(JB) }
func (b *Builder) SetbeAL() { b.SetccAL(JBE) }
func (b *Builder) SetaAL()  { b.SetccAL(JA) }
func (b *Builder) SetaeAL() { b.SetccAL(JAE) }

// ---------------- control flow ----------------

func (b *Builder) Call(label int) {
	b.emit(0xE8)
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkCallRel32, at: at, label: label})
}
func (b *Builder) Jmp(label int) {
	b.emit(0xE9)
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkJmpRel32, at: at, label: label})
}
func (b *Builder) Jcc(cond Cond, label int) {
	b.emit(0x0F, byte(0x80+byte(cond)))
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkJccRel32, at: at, label: label})
}
func (b *Builder) CallRIPMem(label int) {
	b.emit(0xFF, 0x15)
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkRipDisp32, at: at, label: label})
}
func (b *Builder) CallReg(r Reg) {
	b.emitREX(false, 2, 0, int(r), false)
	b.emit(0xFF)
	b.emit(modrm(3, 2, byte(int(r))))
}
func (b *Builder) JmpReg(r Reg) {
	b.emitREX(false, 4, 0, int(r), false)
	b.emit(0xFF)
	b.emit(modrm(3, 4, byte(int(r))))
}

func (b *Builder) RepMovsb() { b.emit(0xF3, 0xA4) }
func (b *Builder) RepStosb() { b.emit(0xF3, 0xAA) }
func (b *Builder) RepMovsq() { b.emit(0xF3, 0x48, 0xA5) }
func (b *Builder) RepStosq() { b.emit(0xF3, 0x48, 0xAB) }

func (b *Builder) LeaRIP(dst Reg, label int) {
	b.emitREX(true, int(dst), 0, 0, false)
	b.emit(0x8D)
	b.emit(modrm(0, byte(int(dst)&7), 5))
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkRipDisp32, at: at, label: label})
}

// RIP-relative loads/stores with an extra constant displacement.
func (b *Builder) MovRegFromRIPDisp(dst Reg, label int, addend int32) {
	b.emitREX(true, int(dst), 0, 0, false)
	b.emit(0x8B)
	b.emit(modrm(0, byte(int(dst)&7), 5))
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkRipDisp32, at: at, label: label, addend: addend})
}
func (b *Builder) MovRIPDispFromReg(label int, addend int32, src Reg) {
	b.emitREX(true, int(src), 0, 0, false)
	b.emit(0x89)
	b.emit(modrm(0, byte(int(src)&7), 5))
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkRipDisp32, at: at, label: label, addend: addend})
}
func (b *Builder) MovSDXmmFromRIPDisp(dst XmmReg, label int, addend int32) {
	b.emit(0xF2)
	b.emitREX(false, int(dst), 0, 0, false)
	b.emit(0x0F, 0x10)
	b.emit(modrm(0, byte(int(dst)&7), 5))
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkRipDisp32, at: at, label: label, addend: addend})
}
func (b *Builder) MovSDRIPDispFromXmm(label int, addend int32, src XmmReg) {
	b.emit(0xF2)
	b.emitREX(false, int(src), 0, 0, false)
	b.emit(0x0F, 0x11)
	b.emit(modrm(0, byte(int(src)&7), 5))
	at := len(b.buf)
	b.RawU32(0)
	b.fixups = append(b.fixups, fixup{kind: fkRipDisp32, at: at, label: label, addend: addend})
}

// ---------------- scalar SSE (double) ----------------

func ssePrefix(b *Builder, prefix byte, w bool, regField int, rm int) {
	if prefix != 0 {
		b.emit(prefix)
	}
	b.emitREX(w, regField, 0, rm, false)
}

func (b *Builder) MovqXmmFromReg64(dst XmmReg, src Reg) {
	b.emit(0x66)
	b.emitREX(true, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x6E)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) MovqReg64FromXmm(dst Reg, src XmmReg) {
	b.emit(0x66)
	b.emitREX(true, int(src), 0, int(dst), false)
	b.emit(0x0F, 0x7E)
	b.emit(modrm(3, byte(int(src)), byte(int(dst))))
}
func (b *Builder) MovdXmmFromReg32(dst XmmReg, src Reg) {
	b.emit(0x66)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x6E)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) MovdReg32FromXmm(dst Reg, src XmmReg) {
	b.emit(0x66)
	b.emitREX(false, int(src), 0, int(dst), false)
	b.emit(0x0F, 0x7E)
	b.emit(modrm(3, byte(int(src)), byte(int(dst))))
}

func (b *Builder) MovSD(dst, src XmmReg) {
	b.emit(0xF2)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x10)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) MovSDXmmFromBaseDisp(dst XmmReg, base Reg, disp int32) {
	b.emit(0xF2)
	b.emitREX(false, int(dst), 0, int(base), false)
	b.emit(0x0F, 0x10)
	b.emitMemModRM(int(dst), base, disp, false)
}
func (b *Builder) MovSDBaseDispFromXmm(base Reg, disp int32, src XmmReg) {
	b.emit(0xF2)
	b.emitREX(false, int(src), 0, int(base), false)
	b.emit(0x0F, 0x11)
	b.emitMemModRM(int(src), base, disp, false)
}

func (b *Builder) AddSD(dst, src XmmReg)  { b.sseOp(0x58, dst, src) }
func (b *Builder) SubSD(dst, src XmmReg)  { b.sseOp(0x5C, dst, src) }
func (b *Builder) MulSD(dst, src XmmReg)  { b.sseOp(0x59, dst, src) }
func (b *Builder) DivSD(dst, src XmmReg)  { b.sseOp(0x5E, dst, src) }
func (b *Builder) SqrtSD(dst, src XmmReg) { b.sseOp(0x51, dst, src) }
func (b *Builder) MinSD(dst, src XmmReg)  { b.sseOp(0x5D, dst, src) }
func (b *Builder) MaxSD(dst, src XmmReg)  { b.sseOp(0x5F, dst, src) }
func (b *Builder) sseOp(op byte, dst, src XmmReg) {
	b.emit(0xF2)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, op)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}

func (b *Builder) UComiSD(a, breg XmmReg) {
	b.emit(0x66)
	b.emitREX(false, int(a), 0, int(breg), false)
	b.emit(0x0F, 0x2E)
	b.emit(modrm(3, byte(int(a)), byte(int(breg))))
}

func (b *Builder) XorPD(dst, src XmmReg) {
	b.emit(0x66)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x57)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) AndPD(dst, src XmmReg) {
	b.emit(0x66)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x54)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) OrPD(dst, src XmmReg) {
	b.emit(0x66)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x56)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) PXor(dst, src XmmReg) {
	b.emit(0x66)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0xEF)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}

func (b *Builder) Cvtsi2sdXmmFromReg64(dst XmmReg, src Reg) {
	b.emit(0xF2)
	b.emitREX(true, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x2A)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) Cvttsd2siReg64FromXmm(dst Reg, src XmmReg) {
	b.emit(0xF2)
	b.emitREX(true, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x2C)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) Cvttsd2siReg32FromXmm(dst Reg, src XmmReg) {
	b.emit(0xF2)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x2C)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}

// legacy single-precision helpers (not used by new codegen, kept for completeness)
func (b *Builder) AddSS(dst, src XmmReg) {
	b.emit(0xF3)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x58)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) Cvtsi2ssXmmFromReg64(dst XmmReg, src Reg) {
	b.emit(0xF3)
	b.emitREX(true, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x2A)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) Cvtsi2ssXmmFromReg32(dst XmmReg, src Reg) {
	b.emit(0xF3)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x2A)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) Cvttss2siReg32FromXmm(dst Reg, src XmmReg) {
	b.emit(0xF3)
	b.emitREX(false, int(dst), 0, int(src), false)
	b.emit(0x0F, 0x2C)
	b.emit(modrm(3, byte(int(dst)), byte(int(src))))
}
func (b *Builder) UComiss(a, breg XmmReg) {
	b.emitREX(false, int(a), 0, int(breg), false)
	b.emit(0x0F, 0x2E)
	b.emit(modrm(3, byte(int(a)), byte(int(breg))))
}
