// Copyright 2026 Zintix Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package gachabin 讀寫 gacha.bin：optimal 的 gacha 檔，和 seed_bank.bin 成對使用。
//
// gacha.bin 是一張 alias 表，決定每次從 seed bank 抽哪一筆快照。所有整數與浮點數都是
// little-endian，檔案由 64 bytes 的檔頭與兩個區段組成，長度剛好是 64+12×size：
//
//	offset  0  magic               8 bytes  "PLGACHA\x00"
//	offset  8  version             u32      目前為 1
//	offset 12  seed_len            u32      seed bank 每筆快照的 bytes 數
//	offset 16  size                u64      alias 表的筆數，也是 seed bank 的筆數
//	offset 24  snapshot_format_id  8 bytes  PRNG 快照格式字串 sha256 的前 8 bytes；全 0 表示未指定
//	offset 32  reserved            32 bytes 必須全為 0
//	offset 64  prob                size×8   float64：第 i 欄取 i 的機率
//	           aliases             size×4   uint32：第 i 欄沒有取 i 時改取的欄
//
// 抽樣時先等機率選一欄 i，以 prob[i] 的機率取 i，否則取 aliases[i]；取得的編號 k 對應
// seed bank 的第 k 筆快照，也就是 bytes [k×seed_len, (k+1)×seed_len)。
//
// 檔案可以直接唯讀 mmap：Parse 回傳的區段只是輸入 bytes 的切片，不複製。
package gachabin

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"

	"github.com/zintix-labs/problab/sdk/sampler"
)

const (
	// FileName 是發布目錄中 gacha 檔的檔名，和 seed_bank.bin 成對。
	FileName = "gacha.bin"
	// Version 是這個套件寫出與讀取的格式版本。
	Version = 1
	// HeaderSize 是檔頭的 bytes 數，prob 區段從這裡開始。
	HeaderSize = 64

	probWidth  = 8
	aliasWidth = 4
	entryWidth = probWidth + aliasWidth
)

var magic = [8]byte{'P', 'L', 'G', 'A', 'C', 'H', 'A', 0}

// FormatID 是 PRNG 快照格式字串的識別：sha256 的前 8 bytes。全 0 表示未指定。
type FormatID [8]byte

// SnapshotFormatID 回傳快照格式字串的識別；空字串回傳全 0（未指定）。
func SnapshotFormatID(format string) FormatID {
	var id FormatID
	if format == "" {
		return id
	}
	sum := sha256.Sum256([]byte(format))
	copy(id[:], sum[:len(id)])
	return id
}

// Unspecified 回報識別是否為全 0。
func (id FormatID) Unspecified() bool { return id == FormatID{} }

func (id FormatID) String() string {
	if id.Unspecified() {
		return "unspecified"
	}
	return hex.EncodeToString(id[:])
}

// File 是一份解析過檔頭的 gacha.bin。Prob 與 Aliases 是輸入 bytes 的切片（可能是唯讀 mmap），
// 呼叫端不得修改，也必須在使用期間保持輸入 bytes 有效。
type File struct {
	SeedLen        int
	Size           int
	SnapshotFormat FormatID
	Prob           []byte // Size×8 bytes，little-endian float64
	Aliases        []byte // Size×4 bytes，little-endian uint32
}

// Encode 把 alias 表寫成 gacha.bin。snapshotFormat 是 seed bank 快照的格式字串，空字串表示未指定。
func Encode(table *sampler.AliasTableF64, seedLen int, snapshotFormat string) ([]byte, error) {
	if err := validateTable(table); err != nil {
		return nil, err
	}
	if seedLen <= 0 || uint64(seedLen) > math.MaxUint32 {
		return nil, fmt.Errorf("gachabin: seed_len must be in [1,%d]: %d", uint64(math.MaxUint32), seedLen)
	}
	size := table.Size
	if size > (math.MaxInt-HeaderSize)/entryWidth {
		return nil, fmt.Errorf("gachabin: size overflows the file length: %d", size)
	}
	out := make([]byte, HeaderSize+size*entryWidth)
	copy(out[0:8], magic[:])
	binary.LittleEndian.PutUint32(out[8:12], Version)
	binary.LittleEndian.PutUint32(out[12:16], uint32(seedLen))
	binary.LittleEndian.PutUint64(out[16:24], uint64(size))
	id := SnapshotFormatID(snapshotFormat)
	copy(out[24:32], id[:])
	prob := out[HeaderSize : HeaderSize+size*probWidth]
	aliases := out[HeaderSize+size*probWidth:]
	for i := 0; i < size; i++ {
		binary.LittleEndian.PutUint64(prob[i*probWidth:], math.Float64bits(table.Prob[i]))
		binary.LittleEndian.PutUint32(aliases[i*aliasWidth:], uint32(table.Aliases[i]))
	}
	return out, nil
}

// validateTable 檢查 alias 表的維度與每一筆的值，規則和 Parse 後 Table 的檢查相同。
func validateTable(t *sampler.AliasTableF64) error {
	if t == nil {
		return fmt.Errorf("gachabin: alias table is nil")
	}
	if t.Size <= 0 || len(t.Prob) != t.Size || len(t.Aliases) != t.Size {
		return fmt.Errorf("gachabin: invalid alias table dimensions: size=%d prob=%d aliases=%d", t.Size, len(t.Prob), len(t.Aliases))
	}
	if uint64(t.Size) > math.MaxUint32+1 {
		return fmt.Errorf("gachabin: alias table has %d entries; aliases are uint32, so at most %d", t.Size, uint64(math.MaxUint32)+1)
	}
	for i := 0; i < t.Size; i++ {
		if p := t.Prob[i]; math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
			return fmt.Errorf("gachabin: invalid alias probability at %d", i)
		}
		if a := t.Aliases[i]; a < 0 || a >= t.Size {
			return fmt.Errorf("gachabin: invalid alias index at %d: %d", i, a)
		}
	}
	return nil
}

// Parse 檢查檔頭與檔案長度，回傳指向 data 的 File，不複製也不逐筆檢查。逐筆檢查在 Table。
func Parse(data []byte) (*File, error) {
	if len(data) < HeaderSize {
		if IsLegacy(data) {
			return nil, errLegacy
		}
		return nil, fmt.Errorf("gachabin: file is %d bytes, shorter than the %d-byte header", len(data), HeaderSize)
	}
	if !bytes.Equal(data[0:8], magic[:]) {
		if IsLegacy(data) {
			return nil, errLegacy
		}
		return nil, fmt.Errorf("gachabin: not a gacha.bin file (bad magic)")
	}
	if v := binary.LittleEndian.Uint32(data[8:12]); v != Version {
		return nil, fmt.Errorf("gachabin: unsupported version %d (this build reads version %d)", v, Version)
	}
	for _, b := range data[32:HeaderSize] {
		if b != 0 {
			return nil, fmt.Errorf("gachabin: reserved header bytes must be zero")
		}
	}
	seedLen := binary.LittleEndian.Uint32(data[12:16])
	if seedLen == 0 {
		return nil, fmt.Errorf("gachabin: seed_len must be > 0")
	}
	size := binary.LittleEndian.Uint64(data[16:24])
	if size == 0 {
		return nil, fmt.Errorf("gachabin: size must be > 0")
	}
	if size > math.MaxUint32+1 || size > uint64((math.MaxInt-HeaderSize)/entryWidth) {
		return nil, fmt.Errorf("gachabin: size is out of range: %d", size)
	}
	n := int(size)
	if want := HeaderSize + n*entryWidth; len(data) != want {
		return nil, fmt.Errorf("gachabin: file is %d bytes, want %d for %d entries", len(data), want, n)
	}
	f := &File{SeedLen: int(seedLen), Size: n}
	copy(f.SnapshotFormat[:], data[24:32])
	f.Prob = data[HeaderSize : HeaderSize+n*probWidth : HeaderSize+n*probWidth]
	f.Aliases = data[HeaderSize+n*probWidth:]
	return f, nil
}

// Table 逐筆檢查兩個區段，回傳直接讀取它們的 alias 表。抽樣結果與消耗的亂數和
// sampler.AliasTableF64 相同。
func (f *File) Table() (*sampler.AliasTableF64Binary, error) {
	t, err := sampler.NewAliasTableF64Binary(f.Prob, f.Aliases, f.Size)
	if err != nil {
		return nil, fmt.Errorf("gachabin: %w", err)
	}
	return t, nil
}

// AliasTable 把兩個區段解碼成一份新的 sampler.AliasTableF64，並逐筆檢查。
func (f *File) AliasTable() (*sampler.AliasTableF64, error) {
	t := &sampler.AliasTableF64{Prob: make([]float64, f.Size), Aliases: make([]int, f.Size), Size: f.Size}
	for i := 0; i < f.Size; i++ {
		t.Prob[i] = math.Float64frombits(binary.LittleEndian.Uint64(f.Prob[i*probWidth:]))
		t.Aliases[i] = int(binary.LittleEndian.Uint32(f.Aliases[i*aliasWidth:]))
	}
	if err := validateTable(t); err != nil {
		return nil, err
	}
	return t, nil
}

// CheckSnapshotFormat 確認檔案記錄的快照格式和 runtime 的 PRNG 相符。檔案未指定格式時
// 不檢查；檔案有指定而 runtime 回報不同的格式（包括沒有回報任何格式）時回傳錯誤。
func (f *File) CheckSnapshotFormat(runtimeFormat string) error {
	if f.SnapshotFormat.Unspecified() {
		return nil
	}
	if runtimeFormat == "" {
		return fmt.Errorf("gachabin: the file records snapshot format %s but the runtime PRNG reports none", f.SnapshotFormat)
	}
	if got := SnapshotFormatID(runtimeFormat); got != f.SnapshotFormat {
		return fmt.Errorf("gachabin: snapshot format mismatch: file=%s runtime=%s (%q)", f.SnapshotFormat, got, runtimeFormat)
	}
	return nil
}
