package symbol

import (
	"bytes"
	"debug/elf"
)

// This file finds the functions that no symbol table names.

// nameless lists the functions of a stripped file without their names. A program needs to know
// where they are when it throws an exception, so compilers write that down for each function in
// .eh_frame, and linkers write an index for it, .eh_frame_hdr. All of them write that in the same way:
// 4 bytes about the format, where .eh_frame is, how many functions there are, and for each one where
// it begins and where its entry is. Both count from the beginning of the index.
func (f *File) nameless() []function {
	index, entries := f.section(".eh_frame_hdr"), f.section(".eh_frame")
	if index == nil || entries == nil || index.size > f.left/2 || entries.size > f.left/2 {
		return nil
	}
	list, data := f.data(index), f.data(entries)
	if len(list) < 12 || string(list[:4]) != "\x01\x1b\x03\x3b" {
		return nil
	}
	count := min(int(f.order.Uint32(list[8:])), len(list)/8-1, maxFunctions)
	all := make([]function, 0, count)
	distance := func(b []byte) uint64 { return uint64(int64(int32(f.order.Uint32(b)))) } // forwards or backwards
	for list = list[12:]; len(all) < count && len(list) >= 8; list = list[8:] {
		s := function{addr: index.addr + distance(list)}
		// The entry has its length, its kind, the beginning again, and the size of the function. The
		// beginning counts from the place where it is written.
		at := index.addr + distance(list[4:]) - entries.addr
		if uint64(len(data)) >= 16 && at <= uint64(len(data))-16 && entries.addr+at+8+distance(data[at+8:]) == s.addr {
			s.size = uint64(f.order.Uint32(data[at+12:]))
		}
		all = append(all, s)
	}
	return all
}

// stubs lists the few bytes of code through which a program calls each function of another
// library. objdump and perf call them "memcpy@plt", and so do we. A stub jumps to the address in a
// slot, and the file tells the dynamic linker which function's address belongs into which slot.
func (f *File) stubs() []function {
	if f.machine != elf.EM_X86_64 || !f.wide {
		return nil
	}
	slots := map[uint64]uint64{} // the symbol of each slot
	var symbols, names []byte
	for i := range f.sections {
		s := &f.sections[i]
		if s.kind != elf.SHT_RELA || s.flags&elf.SHF_ALLOC == 0 || int(s.link) >= len(f.sections) || f.sections[s.link].kind != elf.SHT_DYNSYM {
			continue
		}
		table := &f.sections[s.link]
		if symbols = f.data(table); int(table.link) < len(f.sections) {
			names = f.data(&f.sections[table.link])
		}
		for list := f.data(s); len(list) >= 24 && len(slots) < maxFunctions; list = list[24:] {
			info := f.order.Uint64(list[8:])
			if kind := elf.R_X86_64(info & 0xffffffff); kind == elf.R_X86_64_JMP_SLOT || kind == elf.R_X86_64_GLOB_DAT {
				slots[f.order.Uint64(list)] = info >> 32
			}
		}
	}
	var all []function
	for i := range f.sections {
		s := &f.sections[i]
		if s.name != ".plt" && s.name != ".plt.sec" && s.name != ".plt.got" {
			continue
		}
		code, jump, size := f.data(s), []byte("\xff\x25"), 16 // jmp *slot(%rip), and how long a stub is
		if s.name == ".plt.got" && bytes.HasPrefix(code, jump) {
			size = 8
		}
		for at := 0; ; at += 6 {
			next := bytes.Index(code[at:], jump)
			if next < 0 || at+next+6 > len(code) {
				break
			}
			at += next
			slot := s.addr + uint64(at) + 6 + uint64(int64(int32(f.order.Uint32(code[at+2:]))))
			symbol, ok := slots[slot]
			if !ok || symbol >= uint64(len(symbols)/elf.Sym64Size) {
				continue
			}
			if !f.add(&all, s.addr+uint64(at-at%size), uint64(size), names, uint64(f.order.Uint32(symbols[symbol*elf.Sym64Size:]))) {
				return nil
			}
		}
	}
	for i := range all {
		all[i].name += "@plt"
	}
	return all
}
