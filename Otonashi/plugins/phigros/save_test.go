package phigros

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// ---------------------------------------------------------------------------
// In-memory KV store stub (implements sdk.KVStore)
// ---------------------------------------------------------------------------

type memoryKVStore struct {
	mu       sync.Mutex
	data     map[string][]byte
	setErr   error
	getErr   error
	delErr   error
	setCalls int
}

func newMemoryKVStore() *memoryKVStore {
	return &memoryKVStore{data: map[string][]byte{}}
}

func (s *memoryKVStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return nil, s.getErr
	}
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *memoryKVStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return s.setErr
	}
	if ttl < 0 {
		return sdk.ErrInvalidTTL
	}
	s.setCalls++
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *memoryKVStore) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return false, s.setErr
	}
	if _, exists := s.data[key]; exists {
		return false, nil
	}
	s.data[key] = append([]byte(nil), value...)
	return true, nil
}

func (s *memoryKVStore) CompareAndSwap(_ context.Context, key string, expectedOld, newValue []byte, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return false, s.setErr
	}
	current, exists := s.data[key]
	if expectedOld == nil {
		if exists {
			return false, nil
		}
	} else if !exists || !bytes.Equal(current, expectedOld) {
		return false, nil
	}
	s.data[key] = append([]byte(nil), newValue...)
	return true, nil
}

func (s *memoryKVStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.delErr != nil {
		return s.delErr
	}
	delete(s.data, key)
	return nil
}

func (s *memoryKVStore) has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data[key]
	return ok
}

func (s *memoryKVStore) raw(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.data[key])
}

// ---------------------------------------------------------------------------
// Synthetic gameSave builders (AES-256-CBC + PKCS#7, matching the decoder)
// ---------------------------------------------------------------------------

type testChart struct {
	Level int
	Score int
	Acc   float64
	FC    bool
}

type testSongSpec struct {
	ID     string
	Charts []testChart
}

type testSaveSpec struct {
	ChallengeRank int
	Data          int
	Songs         []testSongSpec
}

func buildVarInt(buf *bytes.Buffer, value int) {
	if value < 0x80 {
		buf.WriteByte(byte(value))
		return
	}
	buf.WriteByte(byte(value&0x7f) | 0x80)
	buf.WriteByte(byte(value >> 7))
}

func buildString(buf *bytes.Buffer, value string) {
	buildVarInt(buf, len(value))
	buf.WriteString(value)
}

func encryptSaveBodyForTest(plain []byte) []byte {
	block, err := aes.NewCipher(saveAESKey)
	if err != nil {
		panic(err)
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(padding)}, padding)...)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, saveAESIV).CryptBlocks(out, padded)
	return out
}

func wrapSaveEntryForTest(plain []byte) []byte {
	return append([]byte{saveEntryVersionByte}, encryptSaveBodyForTest(plain)...)
}

func buildTestUserPlain() []byte {
	var buf bytes.Buffer
	buf.WriteByte(0) // flags: showPlayerId=false
	buildString(&buf, "self-intro")
	buildString(&buf, "avatar.png")
	buildString(&buf, "background.png")
	return buf.Bytes()
}

func buildTestProgressPlain(challengeRank, data int) []byte {
	var buf bytes.Buffer
	buf.WriteByte(0) // flags
	buildString(&buf, "chapter-completed")
	buildVarInt(&buf, 0) // songUpdateInfo
	var short [2]byte
	binary.LittleEndian.PutUint16(short[:], uint16(challengeRank))
	buf.Write(short[:])
	for i := 0; i < 5; i++ {
		if i == 0 {
			buildVarInt(&buf, data)
		} else {
			buildVarInt(&buf, 0)
		}
	}
	// unlockFlagOfSpasmodic, Igallta, Rrharil, flagOfSongRecordKey,
	// randomVersionUnlocked, chapter8 flags, chapter8SongUnlocked.
	buf.Write([]byte{0, 0, 0, 0, 0, 0, 0})
	return buf.Bytes()
}

func buildTestRecordPlain(songs []testSongSpec) []byte {
	var buf bytes.Buffer
	buildVarInt(&buf, len(songs))
	for _, song := range songs {
		buildString(&buf, song.ID)
		buildVarInt(&buf, 0) // skipped per-song varint
		var lengthMask, fcMask byte
		for _, chart := range song.Charts {
			lengthMask |= 1 << uint(chart.Level)
			if chart.FC {
				fcMask |= 1 << uint(chart.Level)
			}
		}
		buf.WriteByte(lengthMask)
		buf.WriteByte(fcMask)
		for level := 0; level <= saveLevelLegacy; level++ {
			for _, chart := range song.Charts {
				if chart.Level != level {
					continue
				}
				var word [4]byte
				binary.LittleEndian.PutUint32(word[:], uint32(int32(chart.Score)))
				buf.Write(word[:])
				binary.LittleEndian.PutUint32(word[:], math.Float32bits(float32(chart.Acc)))
				buf.Write(word[:])
			}
		}
	}
	return buf.Bytes()
}

func buildTestSummaryBase64(version, challengeRank int, rankingScore float64, avatar string) string {
	var buf bytes.Buffer
	buf.WriteByte(byte(version))
	var short [2]byte
	binary.LittleEndian.PutUint16(short[:], uint16(challengeRank))
	buf.Write(short[:])
	var word [4]byte
	binary.LittleEndian.PutUint32(word[:], math.Float32bits(float32(rankingScore)))
	buf.Write(word[:])
	buildVarInt(&buf, 3) // gameVersion
	buildString(&buf, avatar)
	zero := []byte{0, 0}
	for i := 0; i < saveLevelCount; i++ {
		buf.Write(zero) // cleared
		buf.Write(zero) // fullCombo
		buf.Write(zero) // phi
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func buildTestSaveZip(t *testing.T, spec testSaveSpec) []byte {
	t.Helper()
	entries := map[string][]byte{
		saveZipUserEntry:     wrapSaveEntryForTest(buildTestUserPlain()),
		saveZipProgressEntry: wrapSaveEntryForTest(buildTestProgressPlain(spec.ChallengeRank, spec.Data)),
		saveZipRecordEntry:   wrapSaveEntryForTest(buildTestRecordPlain(spec.Songs)),
		"settings":           wrapSaveEntryForTest([]byte{0}),
	}
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, name := range []string{saveZipUserEntry, saveZipProgressEntry, saveZipRecordEntry, "settings"} {
		w, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entries[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ---------------------------------------------------------------------------
// Fake LeanCloud / TapTap cloud-save server
// ---------------------------------------------------------------------------

type fakeCloudServer struct {
	mu            sync.Mutex
	baseURL       string
	sessionToken  string
	nickname      string
	summaryB64    string
	modifiedISO   string
	zipBytes      []byte
	usersStatus   int
	savesStatus   int
	zipStatus     int
	usersRawBody  []byte
	savesRawBody  []byte
	savesOverride []byte
	requests      int
	fileRequests  int
	lastSession   string
	lastLCID      string
	lastLCKey     string
	lastLCUA      string
}

func newFakeCloudServer(t *testing.T) (*fakeCloudServer, *httptest.Server) {
	t.Helper()
	server := &fakeCloudServer{
		nickname:    "Test Player",
		modifiedISO: "2026-12-20T10:00:00.000Z",
	}
	ts := httptest.NewServer(server)
	t.Cleanup(ts.Close)
	server.baseURL = ts.URL
	return server, ts
}

func (f *fakeCloudServer) setSave(zipBytes []byte, summaryB64, modifiedISO string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zipBytes = zipBytes
	f.summaryB64 = summaryB64
	f.modifiedISO = modifiedISO
}

func (f *fakeCloudServer) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func (f *fakeCloudServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	session := r.Header.Get("X-LC-Session")
	base := f.baseURL
	if r.URL.Path == "/users/me" || r.URL.Path == "/classes/_GameSave" {
		f.lastSession = session
		f.lastLCID = r.Header.Get("X-LC-Id")
		f.lastLCKey = r.Header.Get("X-LC-Key")
		f.lastLCUA = r.Header.Get("User-Agent")
	}
	f.mu.Unlock()

	switch r.URL.Path {
	case "/users/me":
		if f.usersStatus != 0 {
			w.WriteHeader(f.usersStatus)
			return
		}
		if len(f.usersRawBody) > 0 {
			_, _ = w.Write(f.usersRawBody)
			return
		}
		if f.sessionToken != "" && session != f.sessionToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"nickname": f.nickname, "objectId": "user-1"})
	case "/classes/_GameSave":
		if f.savesStatus != 0 {
			w.WriteHeader(f.savesStatus)
			return
		}
		if len(f.savesRawBody) > 0 {
			_, _ = w.Write(f.savesRawBody)
			return
		}
		if f.sessionToken != "" && session != f.sessionToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		results := []map[string]any{{
			"objectId":   "save-1",
			"summary":    f.summaryB64,
			"gameFile":   map[string]any{"url": base + "/files/gameSave.zip", "objectId": "file-1"},
			"modifiedAt": map[string]any{"__type": "Date", "iso": f.modifiedISO},
			"updatedAt":  f.modifiedISO,
		}}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	case "/files/gameSave.zip":
		f.mu.Lock()
		f.fileRequests++
		f.mu.Unlock()
		if f.zipStatus != 0 {
			w.WriteHeader(f.zipStatus)
			return
		}
		_, _ = w.Write(f.zipBytes)
	default:
		http.NotFound(w, r)
	}
}

// ---------------------------------------------------------------------------
// Shared test fixtures
// ---------------------------------------------------------------------------

const (
	testSessionToken  = "TokenABCDEFGH12345678"
	testSessionToken2 = "SecondToken9876543210"
)

var fixedSaveNow = time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)

func newSaveTestCatalogConfig(t *testing.T) staticConfig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "info")
	writeSynthLocalCatalog(t, dir, strings.Join([]string{
		"id,song,composer,illustrator,EZ,HD,IN,AT",
		"t.alpha,Alpha Track,CompA,IllA,CE,CH,CI,CA",
		"t.beta,Beta Track,CompB,IllB,CE,CH,CI,CA",
		"t.gamma,Gamma Track,CompC,IllC,CE,CH,CI,CA",
		"t.delta,Delta Track,CompD,IllD,CE,CH,CI,CA",
		"t.omega,Omega Track,CompE,IllE,CE,CH,CI,CA",
	}, "\n"), strings.Join([]string{
		"id,EZ,HD,IN,AT",
		"t.alpha,5.0,10.0,15.0,16.0",
		"t.beta,5.0,10.0,14.0,15.0",
		"t.gamma,5.0,10.0,13.0,15.6",
		"t.delta,4.0,9.0,12.0,14.0",
		"t.omega,2.0,7.0,11.0,13.0",
	}, "\n"), "")
	return staticConfig{"local_data_dir": json.RawMessage(fmt.Sprintf("%q", dir))}
}

func newSaveTestContext(sender sdk.Sender, renderer sdk.Renderer, cfg sdk.ConfigView, store sdk.KVStore, text string) *sdk.Context {
	ctx := newTestContext(sender, renderer, cfg, text)
	ctx.Store = store
	ctx.Event.MessageType = "private"
	ctx.Runtime.MessageType = "private"
	return ctx
}

func datasetSaveA(t *testing.T) []byte {
	return buildTestSaveZip(t, testSaveSpec{
		ChallengeRank: 345, // 蓝 45
		Data:          12345,
		Songs: []testSongSpec{
			{ID: "t.alpha", Charts: []testChart{
				{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true},
				{Level: saveLevelAT, Score: 990000, Acc: 99.0},
			}},
			{ID: "t.beta", Charts: []testChart{
				// 100% ACC without the FC bit: FC is implied by score/acc.
				{Level: saveLevelAT, Score: 1000000, Acc: 100.0, FC: false},
			}},
			{ID: "t.gamma", Charts: []testChart{
				{Level: saveLevelAT, Score: 990000, Acc: 99.0},
				{Level: saveLevelLegacy, Score: 888888, Acc: 88.0}, // LEGACY must be parsed then ignored
			}},
			{ID: "t.delta", Charts: []testChart{
				{Level: saveLevelIN, Score: 950000, Acc: 95.0, FC: true},
			}},
			{ID: "t.omega", Charts: []testChart{
				// ACC < 70%: single-chart RKS stays 0 but the record still counts.
				{Level: saveLevelIN, Score: 600000, Acc: 60.0},
			}},
		},
	})
}

func datasetSaveB(t *testing.T) []byte {
	return buildTestSaveZip(t, testSaveSpec{
		ChallengeRank: 451, // 红 51
		Data:          23456,
		Songs: []testSongSpec{
			{ID: "t.alpha", Charts: []testChart{
				{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true},
				{Level: saveLevelAT, Score: 985000, Acc: 98.5},
			}},
			{ID: "t.beta", Charts: []testChart{
				{Level: saveLevelAT, Score: 1000000, Acc: 100.0, FC: true},
			}},
			{ID: "t.gamma", Charts: []testChart{
				{Level: saveLevelAT, Score: 1000000, Acc: 100.0, FC: true},
			}},
			{ID: "t.delta", Charts: []testChart{
				{Level: saveLevelIN, Score: 950000, Acc: 95.0, FC: true},
			}},
		},
	})
}

// expectedDatasetRKS mirrors the Phigros B30 rule independently of
// computeB30: Phi 3 = top 3 100% ACC charts, Best 27 = top 27 by RKS
// (overlapping), total = (sumPhi + sumBest) / 30.
type expectedChart struct {
	constant float64
	acc      float64
}

func expectedChartRKS(chart expectedChart) float64 {
	if chart.acc < minScoreACC-calcEpsilon {
		return 0
	}
	ratio := (chart.acc - 55.0) / 45.0
	return ratio * ratio * chart.constant
}

func expectedB30(charts []expectedChart) (total, p3Mean, b27Mean float64) {
	values := make([]float64, 0, len(charts))
	phiValues := make([]float64, 0, 3)
	for _, chart := range charts {
		rks := expectedChartRKS(chart)
		values = append(values, rks)
		if chart.acc >= 100-calcEpsilon {
			phiValues = append(phiValues, rks)
		}
	}
	sortDesc := func(values []float64) []float64 {
		for i := 1; i < len(values); i++ {
			for j := i; j > 0 && values[j] > values[j-1]; j-- {
				values[j], values[j-1] = values[j-1], values[j]
			}
		}
		return values
	}
	values = sortDesc(values)
	phiValues = sortDesc(phiValues)
	if len(phiValues) > 3 {
		phiValues = phiValues[:3]
	}
	if len(values) > 27 {
		values = values[:27]
	}
	sumPhi, sumBest := 0.0, 0.0
	for _, value := range phiValues {
		sumPhi += value
	}
	for _, value := range values {
		sumBest += value
	}
	return (sumPhi + sumBest) / 30.0, sumPhi / 3.0, sumBest / 27.0
}

// ---------------------------------------------------------------------------
// Codec tests
// ---------------------------------------------------------------------------

func TestDecodeSaveZipSynthetic(t *testing.T) {
	zipBytes := datasetSaveA(t)
	payloads, err := decodeSaveZip(zipBytes)
	if err != nil {
		t.Fatalf("decodeSaveZip: %v", err)
	}
	if payloads.User.SelfIntro != "self-intro" || payloads.User.Avatar != "avatar.png" || payloads.User.Background != "background.png" {
		t.Fatalf("user = %+v", payloads.User)
	}
	if payloads.Progress.ChallengeModeRank != 345 || payloads.Progress.Money[0] != 12345 || payloads.Progress.Completed != "chapter-completed" {
		t.Fatalf("progress = %+v", payloads.Progress)
	}
	alpha := payloads.Records["t.alpha"]
	if alpha == nil {
		t.Fatal("missing t.alpha record")
	}
	if alpha[saveLevelIN].Score != 1000000 || alpha[saveLevelIN].Acc != 100.0 || !alpha[saveLevelIN].FC {
		t.Fatalf("t.alpha IN = %+v", alpha[saveLevelIN])
	}
	if alpha[saveLevelAT].Score != 990000 || math.Abs(alpha[saveLevelAT].Acc-99.0) > 1e-4 || alpha[saveLevelAT].FC {
		t.Fatalf("t.alpha AT = %+v", alpha[saveLevelAT])
	}
	if alpha[saveLevelEZ].Score != 0 || alpha[saveLevelHD].Score != 0 {
		t.Fatalf("t.alpha should have no EZ/HD record: %+v", alpha)
	}
	// 100% ACC without the FC bit must decode as FC.
	beta := payloads.Records["t.beta"]
	if beta == nil || !beta[saveLevelAT].FC {
		t.Fatalf("t.beta FC implied = %+v", beta)
	}
	// LEGACY (level 4) is parsed (so following songs stay aligned) but never stored.
	gamma := payloads.Records["t.gamma"]
	if gamma == nil || gamma[saveLevelAT].Score != 990000 {
		t.Fatalf("t.gamma AT = %+v", gamma)
	}
	delta := payloads.Records["t.delta"]
	if delta == nil || !delta[saveLevelIN].FC || delta[saveLevelIN].Score != 950000 {
		t.Fatalf("t.delta IN = %+v (song alignment after legacy slot)", delta)
	}
	omega := payloads.Records["t.omega"]
	if omega == nil || math.Abs(omega[saveLevelIN].Acc-60.0) > 1e-4 || omega[saveLevelIN].FC {
		t.Fatalf("t.omega IN = %+v", omega)
	}
}

func TestDecodeSaveZipRejectsMalformed(t *testing.T) {
	valid := datasetSaveA(t)

	// Header-only bytes are not a ZIP.
	if _, err := decodeSaveZip([]byte("not a zip")); !errors.Is(err, errSaveFormat) {
		t.Fatalf("invalid zip err = %v", err)
	}

	// Rewrite gameRecord with an unsupported version byte.
	rewriteZip := func(t *testing.T, mutate func(string, []byte) []byte) []byte {
		t.Helper()
		reader, err := zip.NewReader(bytes.NewReader(valid), int64(len(valid)))
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		writer := zip.NewWriter(&buf)
		for _, file := range reader.File {
			rc, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			content := new(bytes.Buffer)
			if _, err := content.ReadFrom(rc); err != nil {
				t.Fatal(err)
			}
			rc.Close()
			if file.Name == saveZipRecordEntry {
				content = bytes.NewBuffer(mutate(file.Name, content.Bytes()))
			}
			w, err := writer.Create(file.Name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(content.Bytes()); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	unsupported := rewriteZip(t, func(_ string, content []byte) []byte {
		content[0] = 2
		return content
	})
	if _, err := decodeSaveZip(unsupported); !errors.Is(err, errSaveUnsupported) {
		t.Fatalf("unsupported version err = %v", err)
	}

	corrupt := rewriteZip(t, func(_ string, content []byte) []byte {
		for i := 4; i < len(content); i++ {
			content[i] ^= 0xff
		}
		return content
	})
	if _, err := decodeSaveZip(corrupt); err == nil {
		t.Fatal("expected corrupt ciphertext to fail")
	}
}

// ---------------------------------------------------------------------------
// Binding / unbinding / update flows
// ---------------------------------------------------------------------------

func TestBindUnbindAndTokenMasking(t *testing.T) {
	server, ts := newFakeCloudServer(t)
	server.sessionToken = testSessionToken
	server.setSave(datasetSaveA(t), buildTestSummaryBase64(2, 345, 2.8, "avatar.png"), "2026-12-20T10:00:00.000Z")

	renderer := newFakeRenderer(t)
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Renderer:      renderer,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	cfg := newSaveTestCatalogConfig(t)
	sender := &fakeSender{}

	// Private bind.
	ctx := newSaveTestContext(sender, nil, cfg, store, "#phi绑定 "+testSessionToken)
	if res, err := instance.handle(context.Background(), ctx); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}
	texts := sender.texts()
	if len(texts) != 1 {
		t.Fatalf("bind texts = %v", texts)
	}
	reply := texts[0]
	if !strings.Contains(reply, "绑定成功") || !strings.Contains(reply, maskSessionToken(testSessionToken)) {
		t.Fatalf("bind reply = %q", reply)
	}
	if strings.Contains(reply, testSessionToken) {
		t.Fatalf("bind reply leaked raw token: %q", reply)
	}
	if strings.Contains(reply, "群聊") {
		t.Fatalf("private bind should not warn about group chat: %q", reply)
	}
	if !store.has(saveTokenKey(3)) || store.raw(saveTokenKey(3)) != testSessionToken {
		t.Fatalf("token not stored under user key: %q", store.raw(saveTokenKey(3)))
	}
	if !store.has(saveSnapshotKey(3)) {
		t.Fatal("snapshot not stored")
	}
	var snapshot saveSnapshot
	if err := json.Unmarshal([]byte(store.raw(saveSnapshotKey(3))), &snapshot); err != nil {
		t.Fatalf("snapshot json: %v", err)
	}
	gammaRKS := 15.6 * ((99.0 - 55.0) / 45.0) * ((99.0 - 55.0) / 45.0)
	deltaRKS := 12.0 * ((95.0 - 55.0) / 45.0) * ((95.0 - 55.0) / 45.0)
	alphaATRKS := 16.0 * ((99.0 - 55.0) / 45.0) * ((99.0 - 55.0) / 45.0)
	wantTotal, _, _ := expectedB30([]expectedChart{
		{15.0, 100.0}, {16.0, 99.0}, {15.0, 100.0}, {15.6, 99.0}, {12.0, 95.0}, {11.0, 60.0},
	})
	if explicit := (15.0 + 15.0 + alphaATRKS + 15.0 + 15.0 + gammaRKS + deltaRKS) / 30.0; math.Abs(wantTotal-explicit) > 1e-12 {
		t.Fatalf("expected helper mismatch: %v vs %v", wantTotal, explicit)
	}
	if math.Abs(snapshot.RKS-wantTotal) > 1e-9 {
		t.Fatalf("snapshot rks = %v, want %v", snapshot.RKS, wantTotal)
	}
	if snapshot.Nickname != "Test Player" || snapshot.Data != "12345 KB" || snapshot.ChallengeModeRank != 345 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if !strings.Contains(reply, fmt.Sprintf("总 RKS：%.4f", wantTotal)) {
		t.Fatalf("bind reply missing RKS: %q", reply)
	}
	if !strings.Contains(reply, "Data：12345 KB") {
		t.Fatalf("bind reply missing formatted Data: %q", reply)
	}
	if server.lastSession != testSessionToken || server.lastLCID != tapTapLCClientID || server.lastLCKey != tapTapLCAppKey {
		t.Fatalf("upstream headers = session %q lc-id %q lc-key %q", server.lastSession, server.lastLCID, server.lastLCKey)
	}

	// Group bind: replies with a privacy warning and still never echoes the token.
	server.sessionToken = testSessionToken2
	groupSender := &fakeSender{}
	groupCtx := newTestContext(groupSender, nil, cfg, "#phi bind "+testSessionToken2)
	groupCtx.Store = store
	if res, err := instance.handle(context.Background(), groupCtx); err != nil || res != sdk.Stop {
		t.Fatalf("group bind res=%v err=%v", res, err)
	}
	groupReply := groupSender.texts()[0]
	if !strings.Contains(groupReply, "群聊") || strings.Contains(groupReply, testSessionToken2) {
		t.Fatalf("group bind reply = %q", groupReply)
	}
	if store.raw(saveTokenKey(3)) != testSessionToken2 {
		t.Fatalf("re-bind should replace token, got %q", store.raw(saveTokenKey(3)))
	}

	// Invalid token formats never touch the network or the store.
	before := server.requestCount()
	for _, bad := range []string{"short", "TokenWithDash-123456", "abc%3Cscript%3E12345678", "1234567890!@#$%^&*()"} {
		badSender := &fakeSender{}
		badCtx := newSaveTestContext(badSender, nil, cfg, store, "#phi绑定 "+bad)
		if res, err := instance.handle(context.Background(), badCtx); err != nil || res != sdk.Stop {
			t.Fatalf("bad token res=%v err=%v", res, err)
		}
		if reply := badSender.texts()[0]; !strings.Contains(reply, "格式无效") || strings.Contains(reply, bad) {
			t.Fatalf("bad token reply = %q", reply)
		}
	}
	if server.requestCount() != before {
		t.Fatalf("invalid token should not hit upstream, requests %d -> %d", before, server.requestCount())
	}

	// Unbind clears both keys.
	unbindSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(unbindSender, nil, cfg, store, "#phi解绑")); err != nil || res != sdk.Stop {
		t.Fatalf("unbind res=%v err=%v", res, err)
	}
	if store.has(saveTokenKey(3)) || store.has(saveSnapshotKey(3)) {
		t.Fatal("unbind did not clear token and snapshot")
	}
	if reply := unbindSender.texts()[0]; !strings.Contains(reply, "解除") {
		t.Fatalf("unbind reply = %q", reply)
	}

	// Unbind again (and English alias) stays idempotent.
	againSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(againSender, nil, cfg, store, "/phi unbind")); err != nil || res != sdk.Stop {
		t.Fatalf("unbind again res=%v err=%v", res, err)
	}
}

func TestBindRequiresStore(t *testing.T) {
	server, ts := newFakeCloudServer(t)
	server.setSave(datasetSaveA(t), buildTestSummaryBase64(2, 0, 0, "a.png"), "2026-12-20T10:00:00.000Z")
	instance := NewWithOptions(Options{HTTPClient: ts.Client(), TapTapBaseURL: ts.URL}).(*plugin)
	cfg := newSaveTestCatalogConfig(t)

	sender := &fakeSender{}
	ctx := newSaveTestContext(sender, nil, cfg, nil, "#phi绑定 "+testSessionToken)
	if res, err := instance.handle(context.Background(), ctx); err != nil || res != sdk.Stop {
		t.Fatalf("nil store res=%v err=%v", res, err)
	}
	if reply := sender.texts()[0]; !strings.Contains(reply, "存储") {
		t.Fatalf("nil store reply = %q", reply)
	}
	if server.requestCount() != 0 {
		t.Fatalf("nil store must not call upstream, requests=%d", server.requestCount())
	}
}

func TestUpdateReportsRKSChange(t *testing.T) {
	server, ts := newFakeCloudServer(t)
	server.sessionToken = testSessionToken
	server.setSave(datasetSaveA(t), buildTestSummaryBase64(2, 345, 2.8, "avatar.png"), "2026-12-20T10:00:00.000Z")
	instance := NewWithOptions(Options{
		HTTPClient:    ts.Client(),
		TapTapBaseURL: ts.URL,
		Now:           func() time.Time { return fixedSaveNow },
	}).(*plugin)
	store := newMemoryKVStore()
	cfg := newSaveTestCatalogConfig(t)

	// Update before binding reports the missing binding.
	preSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(preSender, nil, cfg, store, "#phi更新")); err != nil || res != sdk.Stop {
		t.Fatalf("pre-bind update res=%v err=%v", res, err)
	}
	if reply := preSender.texts()[0]; !strings.Contains(reply, "尚未绑定") {
		t.Fatalf("pre-bind update reply = %q", reply)
	}

	// Bind dataset A.
	if res, err := instance.handle(context.Background(), newSaveTestContext(&fakeSender{}, nil, cfg, store, "#phi绑定 "+testSessionToken)); err != nil || res != sdk.Stop {
		t.Fatalf("bind res=%v err=%v", res, err)
	}

	// Same save -> no change.
	sameSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(sameSender, nil, cfg, store, "#phi更新")); err != nil || res != sdk.Stop {
		t.Fatalf("same update res=%v err=%v", res, err)
	}
	if reply := sameSender.texts()[0]; !strings.Contains(reply, "无变化") {
		t.Fatalf("same-save update reply = %q", reply)
	}

	oldTotal, oldP3, oldB27 := expectedB30([]expectedChart{
		{15.0, 100.0}, {16.0, 99.0}, {15.0, 100.0}, {15.6, 99.0}, {12.0, 95.0}, {11.0, 60.0},
	})

	// New save: gamma AT reaches 100% (3rd phi), alpha AT improves to 98.5%.
	server.setSave(datasetSaveB(t), buildTestSummaryBase64(2, 451, 3.1, "avatar.png"), "2026-12-21T12:30:00.000Z")
	upSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(upSender, nil, cfg, store, "#phi update")); err != nil || res != sdk.Stop {
		t.Fatalf("update res=%v err=%v", res, err)
	}
	reply := upSender.texts()[0]
	newTotal, newP3, newB27 := expectedB30([]expectedChart{
		{15.0, 100.0}, {16.0, 98.5}, {15.0, 100.0}, {15.6, 100.0}, {12.0, 95.0},
	})
	wantChange := fmt.Sprintf("RKS 变化：%.4f → %.4f（%+.4f）", oldTotal, newTotal, newTotal-oldTotal)
	if !strings.Contains(reply, wantChange) {
		t.Fatalf("update reply missing change %q: %q", wantChange, reply)
	}
	if !strings.Contains(reply, fmt.Sprintf("P3 均值：%.4f → %.4f", oldP3, newP3)) || !strings.Contains(reply, fmt.Sprintf("B27 均值：%.4f → %.4f", oldB27, newB27)) {
		t.Fatalf("update reply missing P3/B27 diff: %q", reply)
	}
	if !strings.Contains(reply, "2026-12-21") {
		t.Fatalf("update reply missing updated time: %q", reply)
	}
	var snapshot saveSnapshot
	if err := json.Unmarshal([]byte(store.raw(saveSnapshotKey(3))), &snapshot); err != nil {
		t.Fatalf("snapshot after update: %v", err)
	}
	if math.Abs(snapshot.RKS-newTotal) > 1e-9 || snapshot.Data != "23456 KB" || snapshot.ChallengeModeRank != 451 {
		t.Fatalf("updated snapshot = %+v", snapshot)
	}

	// Deleting the snapshot simulates a first-time sync message on update.
	store.mu.Lock()
	delete(store.data, saveSnapshotKey(3))
	store.mu.Unlock()
	firstSender := &fakeSender{}
	if res, err := instance.handle(context.Background(), newSaveTestContext(firstSender, nil, cfg, store, "#phi更新")); err != nil || res != sdk.Stop {
		t.Fatalf("first-sync update res=%v err=%v", res, err)
	}
	if reply := firstSender.texts()[0]; !strings.Contains(reply, "首次同步") {
		t.Fatalf("first-sync reply = %q", reply)
	}
}

// ---------------------------------------------------------------------------
// Upstream error paths (fully offline via httptest)
// ---------------------------------------------------------------------------

func TestCloudSaveErrorPaths(t *testing.T) {
	cfg := newSaveTestCatalogConfig(t)
	validZip := datasetSaveA(t)
	validSummary := buildTestSummaryBase64(2, 0, 0, "a.png")

	cases := []struct {
		name      string
		setup     func(*fakeCloudServer)
		wantReply string
	}{
		{
			name: "unauthorized token",
			setup: func(f *fakeCloudServer) {
				f.usersStatus = http.StatusUnauthorized
			},
			wantReply: "sessionToken 无效或已过期",
		},
		{
			name: "server error on saves",
			setup: func(f *fakeCloudServer) {
				f.setSave(validZip, validSummary, "2026-12-20T10:00:00.000Z")
				f.savesStatus = http.StatusInternalServerError
			},
			wantReply: "云存档服务暂时不可用",
		},
		{
			name: "empty save list",
			setup: func(f *fakeCloudServer) {
				f.savesRawBody = []byte(`{"results":[]}`)
			},
			wantReply: "未找到云存档",
		},
		{
			name: "save without gameFile",
			setup: func(f *fakeCloudServer) {
				f.savesRawBody = []byte(`{"results":[{"objectId":"s1","summary":"","modifiedAt":{"iso":"2026-12-20T10:00:00Z"}}]}`)
			},
			wantReply: "未找到云存档",
		},
		{
			name: "oversized JSON response",
			setup: func(f *fakeCloudServer) {
				f.usersStatus = 0
				big := make([]byte, maxSaveJSONBytes+64)
				for i := range big {
					big[i] = 'a'
				}
				f.savesRawBody = append([]byte(`{"results":"`), append(big, []byte(`"}`)...)...)
			},
			wantReply: "响应超过大小上限",
		},
		{
			name: "oversized zip response",
			setup: func(f *fakeCloudServer) {
				f.setSave(validZip, validSummary, "2026-12-20T10:00:00.000Z")
				big := make([]byte, maxSaveZipBytes+64)
				f.setSave(big, validSummary, "2026-12-20T10:00:00.000Z")
			},
			wantReply: "响应超过大小上限",
		},
		{
			name: "corrupt zip body",
			setup: func(f *fakeCloudServer) {
				f.setSave([]byte("not a zip archive"), validSummary, "2026-12-20T10:00:00.000Z")
			},
			wantReply: "云存档数据解析失败",
		},
		{
			name: "invalid summary base64",
			setup: func(f *fakeCloudServer) {
				f.setSave(validZip, "!!!not-base64!!!", "2026-12-20T10:00:00.000Z")
			},
			wantReply: "云存档数据解析失败",
		},
		{
			name: "ancient save version",
			setup: func(f *fakeCloudServer) {
				f.setSave(validZip, buildTestSummaryBase64(1, 0, 0, "a.png"), "2026-12-20T10:00:00.000Z")
			},
			wantReply: "存档版本不受支持",
		},
		{
			name: "malformed JSON",
			setup: func(f *fakeCloudServer) {
				f.usersStatus = 0
				f.savesRawBody = []byte("{not json")
			},
			wantReply: "无法识别的数据",
		},
		{
			name: "zip download 404",
			setup: func(f *fakeCloudServer) {
				f.setSave(validZip, validSummary, "2026-12-20T10:00:00.000Z")
				f.zipStatus = http.StatusNotFound
			},
			wantReply: "云存档服务暂时不可用",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, ts := newFakeCloudServer(t)
			tc.setup(server)
			instance := NewWithOptions(Options{HTTPClient: ts.Client(), TapTapBaseURL: ts.URL}).(*plugin)
			store := newMemoryKVStore()
			sender := &fakeSender{}
			ctx := newSaveTestContext(sender, nil, cfg, store, "#phi绑定 "+testSessionToken)
			if res, err := instance.handle(context.Background(), ctx); err != nil || res != sdk.Stop {
				t.Fatalf("res=%v err=%v", res, err)
			}
			reply := sender.texts()[0]
			if !strings.Contains(reply, tc.wantReply) {
				t.Fatalf("reply = %q, want substring %q", reply, tc.wantReply)
			}
			if strings.Contains(reply, testSessionToken) {
				t.Fatalf("reply leaked token: %q", reply)
			}
			if store.has(saveTokenKey(3)) {
				t.Fatalf("failed bind must not persist token")
			}
		})
	}
}

func TestMaskSessionToken(t *testing.T) {
	if got := maskSessionToken("abcdefghijklmnop"); got != "abc…op" {
		t.Fatalf("mask = %q", got)
	}
	if got := maskSessionToken("short"); got != "***" {
		t.Fatalf("short mask = %q", got)
	}
	if maskSessionToken(testSessionToken) == testSessionToken {
		t.Fatal("mask must differ from raw token")
	}
}

// rewriteSaveZipEntry returns a copy of zipBytes with the named entry's bytes
// replaced by mutate(content).
func rewriteSaveZipEntry(t *testing.T, zipBytes []byte, target string, mutate func([]byte) []byte) []byte {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for _, file := range reader.File {
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content := new(bytes.Buffer)
		if _, err := content.ReadFrom(rc); err != nil {
			t.Fatal(err)
		}
		rc.Close()
		data := content.Bytes()
		if file.Name == target {
			data = mutate(append([]byte(nil), data...))
		}
		w, err := writer.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDecodeSaveZipAcceptsNonOneEntryVersions(t *testing.T) {
	valid := datasetSaveA(t)

	// Real Phigros v3.x writes e.g. 3 as the gameProgress version byte; user
	// entries may carry other version bytes too. Both only skip the header
	// byte, so any value must decode.
	withProgress3 := rewriteSaveZipEntry(t, valid, saveZipProgressEntry, func(content []byte) []byte {
		content[0] = 3
		return content
	})
	withUser7 := rewriteSaveZipEntry(t, withProgress3, saveZipUserEntry, func(content []byte) []byte {
		content[0] = 7
		return content
	})
	payloads, err := decodeSaveZip(withUser7)
	if err != nil {
		t.Fatalf("decodeSaveZip with non-1 user/gameProgress versions: %v", err)
	}
	if payloads.Progress.ChallengeModeRank != 345 || payloads.Progress.Money[0] != 12345 {
		t.Fatalf("progress = %+v", payloads.Progress)
	}
	if payloads.User.SelfIntro != "self-intro" {
		t.Fatalf("user = %+v", payloads.User)
	}
	if payloads.Records["t.alpha"] == nil {
		t.Fatal("records missing after version byte tolerance")
	}

	// gameRecord stays pinned to version 1.
	withRecord3 := rewriteSaveZipEntry(t, valid, saveZipRecordEntry, func(content []byte) []byte {
		content[0] = 3
		return content
	})
	if _, err := decodeSaveZip(withRecord3); !errors.Is(err, errSaveUnsupported) {
		t.Fatalf("gameRecord version 3 err = %v, want errSaveUnsupported", err)
	}
}

func TestDecodeGameRecordStripsZeroSuffix(t *testing.T) {
	zipBytes := buildTestSaveZip(t, testSaveSpec{
		ChallengeRank: 100,
		Data:          1,
		Songs: []testSongSpec{
			{ID: "t.alpha.0", Charts: []testChart{{Level: saveLevelIN, Score: 1000000, Acc: 100.0, FC: true}}},
			{ID: "t.beta", Charts: []testChart{{Level: saveLevelAT, Score: 990000, Acc: 99.0}}},
		},
	})
	payloads, err := decodeSaveZip(zipBytes)
	if err != nil {
		t.Fatalf("decodeSaveZip: %v", err)
	}
	if _, exists := payloads.Records["t.alpha.0"]; exists {
		t.Fatal("raw .0 key should be normalized away")
	}
	alpha := payloads.Records["t.alpha"]
	if alpha == nil || alpha[saveLevelIN].Score != 1000000 || !alpha[saveLevelIN].FC {
		t.Fatalf("t.alpha record = %+v", alpha)
	}
	beta := payloads.Records["t.beta"]
	if beta == nil || beta[saveLevelAT].Score != 990000 {
		t.Fatalf("keys without suffix must keep matching: %+v", beta)
	}
}

func TestFormatSaveMoney(t *testing.T) {
	cases := []struct {
		money [5]int
		want  string
	}{
		{[5]int{}, "0 KB"},
		{[5]int{-3, 0, 0, 0, 0}, "0 KB"},
		{[5]int{256, 0, 0, 0, 0}, "256 KB"},
		{[5]int{512, 12, 0, 0, 0}, "12.50 MB"},
		{[5]int{0, 3, 0, 0, 0}, "3.00 MB"},
		{[5]int{0, 0, 2, 0, 0}, "2.00 GB"},
		{[5]int{0, 0, 0, 1, 0}, "1.00 TB"},
		{[5]int{0, 0, 0, 0, 4}, "4.00 PB"},
		{[5]int{100, 200, 300, 400, 500}, "500.39 PB"},
		{[5]int{77, 0, 5, 0, 0}, "5.00 GB"},
	}
	for _, tc := range cases {
		if got := formatSaveMoney(tc.money); got != tc.want {
			t.Fatalf("formatSaveMoney(%v) = %q, want %q", tc.money, got, tc.want)
		}
	}
}
