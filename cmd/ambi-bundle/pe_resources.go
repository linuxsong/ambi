package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"fmt"
)

// The groups are in ascending numeric type order. Within each type, IDs
// start at one; all resources have a single, language-neutral variant.
type resourceGroup struct {
	kind  uint32
	items [][]byte
}

const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
	rtManifest  = 24
)

// windowsResourceObject creates the relocatable .syso consumed by go build.
func windowsResourceObject(s spec, arch string) ([]byte, error) {
	target, ok := resourceMachines[arch]
	if !ok {
		return nil, fmt.Errorf("unsupported Windows resource architecture %q", arch)
	}
	var groups []resourceGroup
	if s.Icon != "" {
		icons, directory, err := windowsIcons(s.Icon)
		if err != nil {
			return nil, err
		}
		groups = append(groups, resourceGroup{rtIcon, icons}, resourceGroup{rtGroupIcon, [][]byte{directory}})
	}
	version, err := versionResource(s)
	if err != nil {
		return nil, err
	}
	manifest, err := windowsManifestXML(s)
	if err != nil {
		return nil, err
	}
	groups = append(groups, resourceGroup{rtVersion, [][]byte{version}}, resourceGroup{rtManifest, [][]byte{manifest}})
	data, fixups := resourceSection(groups)
	return resourceCOFF(target, data, fixups), nil
}

func windowsManifestXML(s spec) ([]byte, error) {
	quads, _, err := versionQuads(s.Version, s.BuildNumber)
	if err != nil {
		return nil, err
	}
	name := s.ID
	if name == "" {
		name = "Ambi.Application"
	}
	version := fmt.Sprintf("%d.%d.%d.%d", quads[0], quads[1], quads[2], quads[3])
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="%s" version="%s"/>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </windowsSettings>
  </application>
</assembly>
`, xmlEscape(name), version)), nil
}

var littleEndian = binary.LittleEndian

// resourceSection writes the three directory levels (type, ID, language),
// followed by the 16-byte data entries and DWORD-aligned resource bytes.
// Directory references are section offsets. Only a data entry's payload
// pointer needs a relocation, so the linker can add the section RVA.
func resourceSection(groups []resourceGroup) (data []byte, fixups []uint32) {
	count := 0
	for _, group := range groups {
		count += len(group.items)
	}
	const directory = 16
	const entry = 8
	const subdirectory = 1 << 31
	typeTable := directory + entry*len(groups)
	nameTable := typeTable + directory*len(groups) + entry*count
	dataEntry := nameTable + (directory+entry)*count
	payloadPos := dataEntry + 16*count
	totalSize := payloadPos
	for _, group := range groups {
		for _, item := range group.items {
			totalSize = (totalSize + 3) &^ 3
			totalSize += len(item)
		}
	}
	totalSize = (totalSize + 3) &^ 3
	data = make([]byte, totalSize)
	fixups = make([]uint32, 0, count)

	littleEndian.PutUint16(data[14:], uint16(len(groups)))
	putEntry := func(offset int, id, target uint32) {
		littleEndian.PutUint32(data[offset:], id)
		littleEndian.PutUint32(data[offset+4:], target)
	}
	for i, group := range groups {
		putEntry(directory+entry*i, group.kind, subdirectory|uint32(typeTable))
		littleEndian.PutUint16(data[typeTable+14:], uint16(len(group.items)))
		for j, item := range group.items {
			putEntry(typeTable+directory+entry*j, uint32(j+1), subdirectory|uint32(nameTable))
			littleEndian.PutUint16(data[nameTable+14:], 1)
			putEntry(nameTable+directory, 0, uint32(dataEntry))

			payloadPos = (payloadPos + 3) &^ 3
			littleEndian.PutUint32(data[dataEntry:], uint32(payloadPos))
			littleEndian.PutUint32(data[dataEntry+4:], uint32(len(item)))
			fixups = append(fixups, uint32(dataEntry))
			copy(data[payloadPos:], item)
			payloadPos += len(item)
			nameTable += directory + entry
			dataEntry += 16
		}
		typeTable += directory + entry*len(group.items)
	}
	return data, fixups
}

func alignDWORD(b []byte) []byte {
	return append(b, make([]byte, -len(b)&3)...)
}

type resourceMachine struct {
	machine, imageRelative uint16
}

var resourceMachines = map[string]resourceMachine{
	"amd64": {pe.IMAGE_FILE_MACHINE_AMD64, 0x0003}, // IMAGE_REL_AMD64_ADDR32NB
}

func resourceCOFF(target resourceMachine, data []byte, fixups []uint32) []byte {
	section := pe.SectionHeader32{
		Name:                [8]byte{'.', 'r', 's', 'r', 'c'},
		SizeOfRawData:       uint32(len(data)),
		PointerToRawData:    uint32(binary.Size(pe.FileHeader{}) + binary.Size(pe.SectionHeader32{})),
		NumberOfRelocations: uint16(len(fixups)),
		Characteristics:     pe.IMAGE_SCN_MEM_READ | pe.IMAGE_SCN_CNT_INITIALIZED_DATA | 0x00300000, // 4-byte alignment
	}
	section.PointerToRelocations = section.PointerToRawData + section.SizeOfRawData
	header := pe.FileHeader{
		Machine: target.machine, NumberOfSections: 1,
		PointerToSymbolTable: section.PointerToRelocations + uint32(binary.Size(pe.Reloc{})*len(fixups)),
		NumberOfSymbols:      2, // section symbol and its auxiliary definition
	}
	var out bytes.Buffer
	binary.Write(&out, littleEndian, header)
	binary.Write(&out, littleEndian, section)
	out.Write(data)
	for _, offset := range fixups {
		binary.Write(&out, littleEndian, pe.Reloc{VirtualAddress: offset, SymbolTableIndex: 0, Type: target.imageRelative})
	}
	binary.Write(&out, littleEndian, pe.COFFSymbol{Name: section.Name, SectionNumber: 1, StorageClass: 3, NumberOfAuxSymbols: 1})
	// IMAGE_AUX_SYMBOL.Section: length and relocation count. The remaining
	// fields are zero for a regular (non-COMDAT) section.
	var aux [pe.COFFSymbolSize]byte
	littleEndian.PutUint32(aux[:], uint32(len(data)))
	littleEndian.PutUint16(aux[4:], uint16(len(fixups)))
	out.Write(aux[:])
	binary.Write(&out, littleEndian, uint32(4)) // empty COFF string table, including its length
	return out.Bytes()
}
