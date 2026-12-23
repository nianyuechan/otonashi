package phigros

// save_codec.go decodes the TapTap cloud-save payload used by Phigros.
//
// The cloud archive (gameSave) is a ZIP with one entry per save segment
// ("user", "gameProgress", "gameRecord", "settings"). Each entry starts with a
// one-byte format version followed by an AES-256-CBC (PKCS#7 padded) body.
// The key and IV below are fixed public constants shipped inside the game
// client, so the decoder needs no user secret beyond the session token used
// for the transport layer. All binary layouts follow the documented field
// order of the game's save classes (little-endian integers, unsigned varints
// with a 7-bit continuation flag on the first byte only).

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
)

// Save difficulty slots stored per song: 0=EZ, 1=HD, 2=IN, 3=AT, 4=LEGACY.
const (
	saveLevelEZ = iota
	saveLevelHD
	saveLevelIN
	saveLevelAT
	saveLevelLegacy

	saveLevelCount = 4 // ranked slots (EZ..AT); LEGACY is decoded but ignored
)

const (
	saveZipUserEntry     = "user"
	saveZipProgressEntry = "gameProgress"
	saveZipRecordEntry   = "gameRecord"

	// saveEntryVersionByte is the default leading version byte of save ZIP
	// entries (also used by test fixtures when synthesizing saves).
	saveEntryVersionByte    = 1
	saveGameRecordVersion   = 1
	saveMinSupportedVersion = 2
)

var (
	errSaveTruncated   = errors.New("phigros: save data truncated")
	errSaveFormat      = errors.New("phigros: invalid save format")
	errSaveDecrypt     = errors.New("phigros: save decrypt failed")
	errSaveUnsupported = errors.New("phigros: unsupported save version")

	saveAESKey = mustDecodeBase64Constant("6Jaa0qVAJZuXkZCLiOa/Ax5tIZVu+taKUN1V1nqwkks=") // 32 bytes
	saveAESIV  = mustDecodeBase64Constant("Kk/wisgNYwcAV8WVGMgyUw==")                     // 16 bytes
)

func mustDecodeBase64Constant(value string) []byte {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		panic("phigros: invalid embedded save codec constant")
	}
	return decoded
}

// saveChartRecord is one decoded difficulty score of a song.
type saveChartRecord struct {
	Level int
	Score int
	Acc   float64
	FC    bool
}

// saveGameUser is the decoded "user" entry (game-side profile fields).
type saveGameUser struct {
	ShowPlayerID bool
	SelfIntro    string
	Avatar       string
	Background   string
}

// saveGameProgress is the decoded "gameProgress" entry.
type saveGameProgress struct {
	Flags                 byte
	Completed             string
	SongUpdateInfo        int
	ChallengeModeRank     int
	Money                 [5]int
	UnlockFlagOfSpasmodic byte
	UnlockFlagOfIgallta   byte
	UnlockFlagOfRrharil   byte
	FlagOfSongRecordKey   byte
	RandomVersionUnlocked byte
	Chapter8Flags         byte
	Chapter8SongUnlocked  byte
}

// saveSummary is the decoded LeanCloud "_GameSave.summary" blob attached to
// every cloud save record before downloading the ZIP itself.
type saveSummary struct {
	SaveVersion       int
	ChallengeModeRank int
	RankingScore      float64
	GameVersion       int
	Avatar            string
	Cleared           [4]int
	FullCombo         [4]int
	Phi               [4]int
}

type decodedSavePayloads struct {
	User     saveGameUser
	Progress saveGameProgress
	Records  map[string]*[saveLevelCount]saveChartRecord
}

// saveReader is a bounds-checked little-endian reader over decrypted bytes.
type saveReader struct {
	data []byte
	pos  int
}

func (r *saveReader) remaining() int { return len(r.data) - r.pos }

func (r *saveReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, errSaveTruncated
	}
	value := r.data[r.pos]
	r.pos++
	return value, nil
}

func (r *saveReader) readUint16() (int, error) {
	if r.remaining() < 2 {
		return 0, errSaveTruncated
	}
	value := int(binary.LittleEndian.Uint16(r.data[r.pos:]))
	r.pos += 2
	return value, nil
}

func (r *saveReader) readInt32() (int, error) {
	if r.remaining() < 4 {
		return 0, errSaveTruncated
	}
	value := int(int32(binary.LittleEndian.Uint32(r.data[r.pos:])))
	r.pos += 4
	return value, nil
}

func (r *saveReader) readFloat32() (float64, error) {
	if r.remaining() < 4 {
		return 0, errSaveTruncated
	}
	bits := binary.LittleEndian.Uint32(r.data[r.pos:])
	r.pos += 4
	return float64(math.Float32frombits(bits)), nil
}

// readVarInt decodes the save's unsigned varint: a single byte when the high
// bit is clear, otherwise a two-byte little-endian 14-bit value.
func (r *saveReader) readVarInt() (int, error) {
	first, err := r.readByte()
	if err != nil {
		return 0, err
	}
	if first < 0x80 {
		return int(first), nil
	}
	second, err := r.readByte()
	if err != nil {
		return 0, err
	}
	return int(first&0x7f) | int(second)<<7, nil
}

// readString reads a varint length prefix followed by UTF-8 bytes.
func (r *saveReader) readString() (string, error) {
	length, err := r.readVarInt()
	if err != nil {
		return "", err
	}
	if length < 0 || r.remaining() < length {
		return "", errSaveTruncated
	}
	value := string(r.data[r.pos : r.pos+length])
	r.pos += length
	return value, nil
}

// decryptSaveBody decrypts an AES-256-CBC/PKCS#7 save segment body.
func decryptSaveBody(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errSaveDecrypt
	}
	block, err := aes.NewCipher(saveAESKey)
	if err != nil {
		return nil, errSaveDecrypt
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, saveAESIV).CryptBlocks(plain, ciphertext)
	return pkcs7Unpad(plain, aes.BlockSize)
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errSaveDecrypt
	}
	padding := int(data[len(data)-1])
	if padding <= 0 || padding > blockSize || padding > len(data) {
		return nil, errSaveDecrypt
	}
	for _, b := range data[len(data)-padding:] {
		if int(b) != padding {
			return nil, errSaveDecrypt
		}
	}
	return data[:len(data)-padding], nil
}

// decryptZipEntry skips the leading version byte of a save ZIP entry and
// decrypts the remaining body. The "user" and "gameProgress" entries accept
// any version byte (real Phigros v3.x writes e.g. 3); only gameRecord pins its
// format version, enforced by decodeSaveZip before calling this helper.
func decryptZipEntry(raw []byte) ([]byte, error) {
	if len(raw) < 2 {
		return nil, errSaveTruncated
	}
	return decryptSaveBody(raw[1:])
}

// canonicalSaveSongID strips the trailing ".0" suffix that real Phigros
// gameRecord keys carry (e.g. "Glaciaxion.SunsetRay.0") so the key matches
// catalog IDs and local illustration names. Keys without the suffix pass
// through unchanged.
func canonicalSaveSongID(songID string) string {
	trimmed := strings.TrimSpace(songID)
	if trimmed == "" {
		return ""
	}
	return strings.TrimSuffix(trimmed, ".0")
}

func decodeGameUser(data []byte) (saveGameUser, error) {
	reader := &saveReader{data: data}
	flags, err := reader.readByte()
	if err != nil {
		return saveGameUser{}, err
	}
	user := saveGameUser{ShowPlayerID: flags&1 != 0}
	if user.SelfIntro, err = reader.readString(); err != nil {
		return saveGameUser{}, err
	}
	if user.Avatar, err = reader.readString(); err != nil {
		return saveGameUser{}, err
	}
	if user.Background, err = reader.readString(); err != nil {
		return saveGameUser{}, err
	}
	return user, nil
}

func decodeGameProgress(data []byte) (saveGameProgress, error) {
	reader := &saveReader{data: data}
	var progress saveGameProgress
	var err error
	if progress.Flags, err = reader.readByte(); err != nil {
		return progress, err
	}
	if progress.Completed, err = reader.readString(); err != nil {
		return progress, err
	}
	if progress.SongUpdateInfo, err = reader.readVarInt(); err != nil {
		return progress, err
	}
	if progress.ChallengeModeRank, err = reader.readUint16(); err != nil {
		return progress, err
	}
	for i := range progress.Money {
		if progress.Money[i], err = reader.readVarInt(); err != nil {
			return progress, err
		}
	}
	bytesToRead := []*byte{
		&progress.UnlockFlagOfSpasmodic,
		&progress.UnlockFlagOfIgallta,
		&progress.UnlockFlagOfRrharil,
		&progress.FlagOfSongRecordKey,
		&progress.RandomVersionUnlocked,
		&progress.Chapter8Flags,
		&progress.Chapter8SongUnlocked,
	}
	for _, target := range bytesToRead {
		if *target, err = reader.readByte(); err != nil {
			return progress, err
		}
	}
	return progress, nil
}

// decodeGameRecord walks the per-song chart records. A song key is followed
// by one skipped varint, then two bitmask bytes (which difficulty slots exist
// and which are full combos) followed by score (int32) and acc (float32) for
// every set bit in slot order EZ..LEGACY.
func decodeGameRecord(data []byte) (map[string]*[saveLevelCount]saveChartRecord, error) {
	reader := &saveReader{data: data}
	if _, err := reader.readVarInt(); err != nil {
		return nil, err
	}
	records := make(map[string]*[saveLevelCount]saveChartRecord)
	for reader.remaining() > 0 {
		songID, err := reader.readString()
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(songID) == "" {
			return nil, errSaveFormat
		}
		if _, err := reader.readVarInt(); err != nil {
			return nil, err
		}
		lengthMask, err := reader.readByte()
		if err != nil {
			return nil, err
		}
		fcMask, err := reader.readByte()
		if err != nil {
			return nil, err
		}
		entry := &[saveLevelCount]saveChartRecord{}
		for level := 0; level <= saveLevelLegacy; level++ {
			if lengthMask&(1<<uint(level)) == 0 {
				continue
			}
			score, err := reader.readInt32()
			if err != nil {
				return nil, err
			}
			acc, err := reader.readFloat32()
			if err != nil {
				return nil, err
			}
			if level >= saveLevelCount {
				continue
			}
			if math.IsNaN(acc) || math.IsInf(acc, 0) {
				continue
			}
			if acc < 0 {
				acc = 0
			}
			if acc > 100 {
				acc = 100
			}
			if score < 0 {
				score = 0
			}
			if score > 1000000 {
				score = 1000000
			}
			fc := (score == 1000000 && acc >= 100-calcEpsilon) || fcMask&(1<<uint(level)) != 0
			entry[level] = saveChartRecord{Level: level, Score: score, Acc: acc, FC: fc}
		}
		records[canonicalSaveSongID(songID)] = entry
	}
	return records, nil
}

func decodeSaveSummary(encoded string) (saveSummary, error) {
	var summary saveSummary
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return summary, errSaveFormat
	}
	reader := &saveReader{data: raw}
	version, err := reader.readByte()
	if err != nil {
		return summary, err
	}
	summary.SaveVersion = int(version)
	if summary.ChallengeModeRank, err = reader.readUint16(); err != nil {
		return summary, err
	}
	if summary.RankingScore, err = reader.readFloat32(); err != nil {
		return summary, err
	}
	if summary.GameVersion, err = reader.readVarInt(); err != nil {
		return summary, err
	}
	if summary.Avatar, err = reader.readString(); err != nil {
		return summary, err
	}
	for level := 0; level < saveLevelCount; level++ {
		if summary.Cleared[level], err = reader.readUint16(); err != nil {
			return summary, err
		}
		if summary.FullCombo[level], err = reader.readUint16(); err != nil {
			return summary, err
		}
		if summary.Phi[level], err = reader.readUint16(); err != nil {
			return summary, err
		}
	}
	return summary, nil
}

func readZipEntry(archive *zip.Reader, name string, maxBytes int64) ([]byte, error) {
	for _, file := range archive.File {
		if file.Name != name {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return nil, errSaveFormat
		}
		defer reader.Close()
		data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
		if err != nil || len(data) == 0 || int64(len(data)) > maxBytes {
			return nil, errSaveFormat
		}
		return data, nil
	}
	return nil, errSaveFormat
}

// decodeSaveZip unpacks the gameSave ZIP bytes into the decoded save payloads.
func decodeSaveZip(zipBytes []byte) (decodedSavePayloads, error) {
	var payloads decodedSavePayloads
	archive, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return payloads, errSaveFormat
	}
	userRaw, err := readZipEntry(archive, saveZipUserEntry, maxSaveZipBytes)
	if err != nil {
		return payloads, err
	}
	progressRaw, err := readZipEntry(archive, saveZipProgressEntry, maxSaveZipBytes)
	if err != nil {
		return payloads, err
	}
	recordRaw, err := readZipEntry(archive, saveZipRecordEntry, maxSaveZipBytes)
	if err != nil {
		return payloads, err
	}
	userPlain, err := decryptZipEntry(userRaw)
	if err != nil {
		return payloads, err
	}
	if payloads.User, err = decodeGameUser(userPlain); err != nil {
		return payloads, err
	}
	progressPlain, err := decryptZipEntry(progressRaw)
	if err != nil {
		return payloads, err
	}
	if payloads.Progress, err = decodeGameProgress(progressPlain); err != nil {
		return payloads, err
	}
	if len(recordRaw) < 2 {
		return payloads, errSaveTruncated
	}
	if recordRaw[0] != saveGameRecordVersion {
		return payloads, errSaveUnsupported
	}
	recordPlain, err := decryptZipEntry(recordRaw)
	if err != nil {
		return payloads, err
	}
	if payloads.Records, err = decodeGameRecord(recordPlain); err != nil {
		return payloads, err
	}
	return payloads, nil
}
