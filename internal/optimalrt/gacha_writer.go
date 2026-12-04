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

package optimalrt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/zintix-labs/problab/gachabin"
	"github.com/zintix-labs/problab/sdk/sampler"
)

const (
	// GachaFile 與 SeedBankFile 是發布目錄中的兩個檔名。
	GachaFile    = gachabin.FileName
	SeedBankFile = "seed_bank.bin"

	gachaPairSchema = "problab.gacha-pair/v2\n"
	pairDirLen      = 16
)

// GachaPair 是要發布的一對 gacha 與 seed bank。Picker 與 SeedBank 由呼叫端擁有，寫出器不修改它們。
// SnapshotFormat 是產生 seed bank 的 PRNG 的快照格式，記錄在 gacha.bin 中；空字串表示未指定。
type GachaPair struct {
	Picker         *sampler.AliasTableF64
	SeedLen        int
	SeedBank       []byte
	SnapshotFormat string
}

// PublishedPair 描述一個已發布（或重用）的發布目錄。
type PublishedPair struct {
	ID       string // 內容身分：64 個十六進位字元
	Dir      string // <parent>/<ID 的前 16 個字元>
	Gacha    string // Dir/gacha.bin
	SeedBank string // Dir/seed_bank.bin
	Reused   bool   // 目錄已存在且內容相同，沒有重新寫出
}

// PublishGachaPair 在 parent 底下發布一對，回傳發布目錄。parent 由呼叫端決定，一對屬於哪個
// bet mode（或之後的哪個入口）都表現在 parent 上，寫出器不解讀它。
//
// 發布目錄以內容身分命名，發布後不再改寫：同一份內容重複發布時重用既有目錄，內容不同卻撞名
// 時回傳錯誤。寫出先在 parent 中的暫存目錄完成，以載入器驗證後整個改名成發布目錄，所以讀者
// 不會看到只寫了一半的一對；任何失敗都會刪除暫存目錄，不影響其他發布目錄。
func PublishGachaPair(parent string, pair GachaPair) (PublishedPair, error) {
	gacha, err := encodeGachaPair(pair)
	if err != nil {
		return PublishedPair{}, fmt.Errorf("publish gacha pair: %w", err)
	}
	id := gachaPairID(gacha, pair.SeedBank)
	target := filepath.Join(parent, id[:pairDirLen])
	published := PublishedPair{
		ID: id, Dir: target,
		Gacha: filepath.Join(target, GachaFile), SeedBank: filepath.Join(target, SeedBankFile),
	}
	if _, err := os.Lstat(target); err == nil {
		return reusePair(published, gacha, pair.SeedBank)
	} else if !os.IsNotExist(err) {
		return PublishedPair{}, fmt.Errorf("publish gacha pair: inspect %s: %w", target, err)
	}

	if err := os.MkdirAll(parent, 0o755); err != nil {
		return PublishedPair{}, fmt.Errorf("publish gacha pair: create %s: %w", parent, err)
	}
	staging, err := os.MkdirTemp(parent, ".pair-")
	if err != nil {
		return PublishedPair{}, fmt.Errorf("publish gacha pair: create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := stagePair(staging, gacha, pair); err != nil {
		return PublishedPair{}, fmt.Errorf("publish gacha pair: %w", err)
	}
	if err := os.Rename(staging, target); err != nil {
		// 另一個寫出者可能同時發布了同一份內容。
		if _, statErr := os.Lstat(target); statErr == nil {
			return reusePair(published, gacha, pair.SeedBank)
		}
		return PublishedPair{}, fmt.Errorf("publish gacha pair: install %s: %w", target, err)
	}
	return published, nil
}

// encodeGachaPair 驗證輸入並回傳 gacha.bin 的內容。
func encodeGachaPair(pair GachaPair) ([]byte, error) {
	gacha, err := gachabin.Encode(pair.Picker, pair.SeedLen, pair.SnapshotFormat)
	if err != nil {
		return nil, err
	}
	size := pair.Picker.Size
	if size > math.MaxInt/pair.SeedLen || len(pair.SeedBank) != size*pair.SeedLen {
		return nil, fmt.Errorf("seed bank size mismatch: got=%d want=%d×%d", len(pair.SeedBank), size, pair.SeedLen)
	}
	return gacha, nil
}

// gachaPairID 以 gacha.bin 與 seed bank 的內容計算內容身分。
func gachaPairID(gacha, bank []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, gachaPairSchema)
	_, _ = fmt.Fprintf(h, "%d\n", len(gacha))
	_, _ = h.Write(gacha)
	_, _ = fmt.Fprintf(h, "%d\n", len(bank))
	_, _ = h.Write(bank)
	return hex.EncodeToString(h.Sum(nil))
}

// stagePair 在暫存目錄寫出兩個檔案，並以載入器讀回驗證。
func stagePair(staging string, gacha []byte, pair GachaPair) error {
	if err := writeSynced(filepath.Join(staging, GachaFile), gacha); err != nil {
		return fmt.Errorf("write %s: %w", GachaFile, err)
	}
	if err := writeSynced(filepath.Join(staging, SeedBankFile), pair.SeedBank); err != nil {
		return fmt.Errorf("write %s: %w", SeedBankFile, err)
	}
	if err := verifyPair(staging, gacha, pair.SeedBank); err != nil {
		return fmt.Errorf("verify staged pair: %w", err)
	}
	source, err := newDirSource(staging)
	if err != nil {
		return err
	}
	check := pairCheck{snapshotSize: pair.SeedLen, snapshotFormat: pair.SnapshotFormat}
	_, closeFn, _, err := loadGachaPair(source, GachaFile, SeedBankFile, check)
	if err != nil {
		return fmt.Errorf("load staged pair: %w", err)
	}
	if err := closeFn(); err != nil {
		return fmt.Errorf("release staged pair: %w", err)
	}
	// MkdirTemp 建立的目錄只有擁有者可讀；發布目錄與其他輸出一樣對所有人可讀。
	return os.Chmod(staging, 0o755)
}

func writeSynced(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func reusePair(published PublishedPair, gacha, bank []byte) (PublishedPair, error) {
	if err := verifyPair(published.Dir, gacha, bank); err != nil {
		return PublishedPair{}, fmt.Errorf("publish gacha pair: %s exists with different content: %w", published.Dir, err)
	}
	published.Reused = true
	return published, nil
}

// verifyPair 檢查目錄中恰好有兩個檔案，且 gacha.bin 與 seed bank 都和預期逐位元組相同。
func verifyPair(dir string, gacha, bank []byte) error {
	if err := verifyFileSet(dir, map[string]struct{}{GachaFile: {}, SeedBankFile: {}}); err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		want []byte
	}{{GachaFile, gacha}, {SeedBankFile, bank}} {
		stored, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil {
			return err
		}
		if !bytes.Equal(stored, f.want) {
			return fmt.Errorf("%s content differs", f.name)
		}
	}
	return nil
}

// verifyFileSet 檢查 dir 中恰好有 expected 列出的一般檔案，沒有子目錄或其他項目。
func verifyFileSet(dir string, expected map[string]struct{}) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	seen := 0
	for _, entry := range entries {
		if _, ok := expected[entry.Name()]; !ok {
			return fmt.Errorf("unexpected entry %q", entry.Name())
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%q is not a regular file", entry.Name())
		}
		seen++
	}
	if seen != len(expected) {
		return fmt.Errorf("missing files: found %d of %d", seen, len(expected))
	}
	return nil
}
