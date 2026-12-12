package duplicate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	oleNoStream  = 0xFFFFFFFF
	oleEndChain  = 0xFFFFFFFE
	maxOLEBlocks = 16384
)

var oleMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

type oleDirectoryEntry struct {
	name               string
	kind               byte
	left, right, child uint32
	size               uint64
}

func readOLEDirectoryMetadata(ctx context.Context, source io.ReaderAt, size int64) (map[string]string, error) {
	header := make([]byte, 512)
	if _, err := source.ReadAt(header, 0); err != nil {
		return nil, err
	}
	if !bytes.Equal(header[:8], oleMagic) {
		return nil, nil
	}
	sectorShift := binary.LittleEndian.Uint16(header[30:])
	if sectorShift != 9 && sectorShift != 12 {
		return nil, fmt.Errorf("无效的 OLE 扇区大小")
	}
	sectorSize := int64(1) << sectorShift
	maxSectors := uint64(size / sectorSize)
	readSector := func(index uint32, data []byte) error {
		if uint64(index)+1 >= maxSectors {
			return fmt.Errorf("OLE 扇区编号越界")
		}
		_, err := source.ReadAt(data, (int64(index)+1)*sectorSize)
		return err
	}
	fatCount := min(binary.LittleEndian.Uint32(header[44:]), maxOLEBlocks)
	fatSectors := make([]uint32, 0, fatCount)
	for offset := 76; offset+4 <= len(header) && len(fatSectors) < int(fatCount); offset += 4 {
		value := binary.LittleEndian.Uint32(header[offset:])
		if value != oleNoStream {
			fatSectors = append(fatSectors, value)
		}
	}
	buffer := make([]byte, sectorSize)
	nextDIF := binary.LittleEndian.Uint32(header[68:])
	difCount := min(binary.LittleEndian.Uint32(header[72:]), maxOLEBlocks)
	for block := uint32(0); block < difCount && len(fatSectors) < int(fatCount); block++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := readSector(nextDIF, buffer); err != nil {
			return nil, err
		}
		for offset := 0; offset+4 < len(buffer) && len(fatSectors) < int(fatCount); offset += 4 {
			value := binary.LittleEndian.Uint32(buffer[offset:])
			if value != oleNoStream {
				fatSectors = append(fatSectors, value)
			}
		}
		nextDIF = binary.LittleEndian.Uint32(buffer[len(buffer)-4:])
	}
	if len(fatSectors) != int(fatCount) {
		return nil, fmt.Errorf("OLE 文件分配表不完整")
	}

	next := binary.LittleEndian.Uint32(header[48:])
	perSector := uint32(sectorSize / 4)
	dirBlock := make([]byte, sectorSize)
	visited := make(map[uint32]bool)
	var entries []oleDirectoryEntry
	for next != oleEndChain {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fatIndex := next / perSector
		if visited[next] || fatIndex >= uint32(len(fatSectors)) || len(visited) >= 4096 {
			return nil, fmt.Errorf("无效的 OLE 目录扇区链")
		}
		visited[next] = true
		if err := readSector(next, dirBlock); err != nil {
			return nil, err
		}
		for offset := 0; offset < len(dirBlock); offset += 128 {
			entries = append(entries, readOLEDirectoryEntry(dirBlock[offset:offset+128], sectorShift == 9))
		}
		if err := readSector(fatSectors[fatIndex], buffer); err != nil {
			return nil, err
		}
		next = binary.LittleEndian.Uint32(buffer[(next%perSector)*4:])
	}
	if len(entries) == 0 || entries[0].kind != 5 {
		return nil, fmt.Errorf("OLE 缺少根目录")
	}
	return buildOLEMetadata(entries), nil
}

func readOLEDirectoryEntry(data []byte, smallSector bool) oleDirectoryEntry {
	entry := oleDirectoryEntry{
		kind: data[66], left: binary.LittleEndian.Uint32(data[68:]), right: binary.LittleEndian.Uint32(data[72:]),
		child: binary.LittleEndian.Uint32(data[76:]), size: binary.LittleEndian.Uint64(data[120:]),
	}
	if smallSector {
		entry.size = uint64(uint32(entry.size))
	}
	length := int(binary.LittleEndian.Uint16(data[64:]))
	if length >= 2 && length <= 64 && length%2 == 0 {
		units := make([]uint16, 0, length/2-1)
		for i := 0; i+2 < length; i += 2 {
			units = append(units, binary.LittleEndian.Uint16(data[i:]))
		}
		entry.name = strings.TrimLeft(string(utf16.Decode(units)), "\u0005")
	}
	return entry
}

func buildOLEMetadata(entries []oleDirectoryEntry) map[string]string {
	type node struct {
		index  uint32
		parent string
	}
	pending := []node{{entries[0].child, ""}}
	visited := map[uint32]bool{0: true}
	var paths, sizes, macros []string
	storageCount := 0
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		i := current.index
		if i >= uint32(len(entries)) || visited[i] {
			continue
		}
		visited[i] = true
		entry := entries[i]
		path := entry.name
		if current.parent != "" {
			path = current.parent + "/" + path
		}
		switch entry.kind {
		case 1:
			storageCount++
			pending = append(pending, node{entry.child, path})
		case 2:
			paths = append(paths, path)
			sizes = append(sizes, path+":"+strconv.FormatUint(entry.size, 10))
			for _, part := range strings.Split(strings.ToLower(path), "/") {
				switch part {
				case "vba", "macro", "macros", "vbaproject.bin", "dir":
					macros = append(macros, path)
				}
			}
		}
		pending = append(pending, node{entry.left, current.parent}, node{entry.right, current.parent})
	}
	fields := map[string]string{"ole_storage_count": strconv.Itoa(storageCount), "ole_stream_count": strconv.Itoa(len(paths)), "ole_has_macro_storage": "否"}
	if len(macros) > 0 {
		fields["ole_has_macro_storage"] = "是"
	}
	slices.Sort(paths)
	slices.Sort(sizes)
	slices.Sort(macros)
	olePathFields(fields, "ole_stream_paths", paths, 120)
	olePathFields(fields, "ole_macro_paths", macros, 40)
	for key, items := range map[string][]string{"ole_stream_paths_fingerprint": paths, "ole_stream_sizes_fingerprint": sizes} {
		if len(items) > 0 {
			hash := sha256.Sum256([]byte(strings.Join(items, "\n")))
			fields[key] = hex.EncodeToString(hash[:])
		}
	}
	return fields
}

func olePathFields(fields map[string]string, key string, items []string, maxItems int) {
	if len(items) == 0 {
		return
	}
	fields[key] = strings.Join(items[:min(len(items), maxItems)], "；")
	if len(items) > maxItems {
		fields[key] += fmt.Sprintf("；另有 %d 项", len(items)-maxItems)
	}
}
