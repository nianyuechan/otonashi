package profile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// profileCardVersion must be bumped when the detail/list/UID template layout
	// or the delivery encoder changes shape, so an old cached image cannot be
	// served after a visual change.
	profileCardVersion           = "4"
	profileCardPNGEntries        = 24
	profileCardPNGBytes          = 48 << 20
	profileCardCacheTTL          = 10 * time.Minute
	profileCardDeliveryMaxBytes  = 512 << 10
	profileCardDmgMaxBytes       = 2 << 20
	profileCardJPEGQuality       = 90
	profileCardJPEGQualityFloor  = 86
	profileCardBackgroundR       = 0x10
	profileCardBackgroundG       = 0x18
	profileCardBackgroundB       = 0x28
	profileCardJPEGQualityStep   = 2
	profileCardDetailCachePrefix = "miao.profile.detail"
	profileCardListCachePrefix   = "miao.profile.list"
	profileCardUIDCachePrefix    = "miao.profile.uid"
)

var profileCardBackgroundColor = color.NRGBA{
	R: profileCardBackgroundR, G: profileCardBackgroundG,
	B: profileCardBackgroundB, A: 0xff,
}

func profileDetailCardKey(request Request, generation string) string {
	version := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%d\x00%t",
		profileCardVersion, generation, request.Game, request.UID,
		request.Name, request.Mode, request.DamageIndex, request.LiangshiCalc,
	)
	return pluginkit.CardPNGKey(profileCardDetailCachePrefix, version, "")
}

func profileListCardKey(view nativeProfileListView, generation string) string {
	type characterState struct {
		ID    int    `json:"id"`
		Face  string `json:"face"`
		Name  string `json:"name"`
		Abbr  string `json:"abbr"`
		Star  int    `json:"star"`
		Level int    `json:"level"`
		Cons  int    `json:"cons"`
		IsNew bool   `json:"isNew"`
	}
	type state struct {
		UID         string           `json:"uid"`
		ServiceName string           `json:"serviceName"`
		Game        string           `json:"game"`
		Updated     int              `json:"updated"`
		Characters  []characterState `json:"characters"`
	}
	snapshot := state{UID: view.UID, ServiceName: view.ServiceName, Game: view.Game, Updated: view.Updated}
	snapshot.Characters = make([]characterState, 0, len(view.Characters))
	for _, character := range view.Characters {
		snapshot.Characters = append(snapshot.Characters, characterState{
			ID: character.ID, Face: character.Face, Name: character.Name, Abbr: character.Abbr,
			Star: character.Star, Level: character.Level, Cons: character.Cons, IsNew: character.IsNew,
		})
	}
	encoded, _ := json.Marshal(snapshot)
	digest := sha256.Sum256(encoded)
	version := profileCardVersion + "\x00" + generation + "\x00" + view.Game + "\x00" + view.UID + "\x00" + hex.EncodeToString(digest[:])
	return pluginkit.CardPNGKey(profileCardListCachePrefix, version, view.HeroURI)
}

func profileUIDCardKey(view nativeUIDListView) string {
	type entryState struct {
		UID     string `json:"uid"`
		Name    string `json:"name"`
		Level   int    `json:"level"`
		Face    string `json:"face"`
		Current bool   `json:"current"`
	}
	type gameState struct {
		Key     string       `json:"key"`
		Name    string       `json:"name"`
		Entries []entryState `json:"entries"`
	}
	type state struct {
		Games   []gameState `json:"games"`
		GSCount int         `json:"gsCount"`
		SRCount int         `json:"srCount"`
		Total   int         `json:"total"`
	}
	snapshot := state{GSCount: view.GSCount, SRCount: view.SRCount, Total: view.Total}
	for _, game := range view.Games {
		gameState := gameState{Key: game.Key, Name: game.Name}
		for _, entry := range game.Entries {
			gameState.Entries = append(gameState.Entries, entryState{
				UID: entry.UID, Name: entry.Name, Level: entry.Level, Face: entry.Face, Current: entry.Current,
			})
		}
		snapshot.Games = append(snapshot.Games, gameState)
	}
	encoded, _ := json.Marshal(snapshot)
	digest := sha256.Sum256(encoded)
	version := profileCardVersion + "\x00" + hex.EncodeToString(digest[:])
	return pluginkit.CardPNGKey(profileCardUIDCachePrefix, version, view.HeroURI)
}

// prepareProfileCardImage flattens transparent pixels onto the deep-indigo card
// background and tries JPEG q90 (then q88/q86 if still above the delivery
// target). Detail damage cards get a 2 MiB ceiling to keep long compact tables
// legible; other cards keep the 512 KiB ceiling. It keeps the original bytes
// whenever JPEG would be larger.
func prepareProfileCardImage(data []byte, mode string) ([]byte, string) {
	if len(data) == 0 {
		return data, "png"
	}
	maxBytes := profileCardDeliveryMaxBytes
	if mode == "dmg" {
		maxBytes = profileCardDmgMaxBytes
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, profileImageFormat(data)
	}
	bounds := picture.Bounds()
	if bounds.Empty() {
		return data, profileImageFormat(data)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: profileCardBackgroundColor}, image.Point{}, draw.Src)
	draw.Draw(canvas, canvas.Bounds(), picture, bounds.Min, draw.Over)

	best := []byte(nil)
	for quality := profileCardJPEGQuality; quality >= profileCardJPEGQualityFloor; quality -= profileCardJPEGQualityStep {
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, canvas, &jpeg.Options{Quality: quality}); err != nil {
			return data, profileImageFormat(data)
		}
		best = encoded.Bytes()
		if encoded.Len() <= maxBytes {
			break
		}
	}
	if len(best) == 0 || len(best) >= len(data) {
		return data, profileImageFormat(data)
	}
	return append([]byte(nil), best...), "jpeg"
}

func profileImageFormat(data []byte) string {
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xd8 {
		return "jpeg"
	}
	return "png"
}

func profileImageSegment(data []byte, format string) sdk.Segment {
	if format == "jpeg" {
		return sdk.ImageJPEG(data)
	}
	return sdk.ImagePNG(data)
}
