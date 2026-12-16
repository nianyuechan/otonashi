package profile

// player_info.go keeps the small per-UID player summary used by the genshin
// uid-list card: nickname, level and the face/banner pair. It mirrors
// miao-plugin Player.faceImgs: the first exposed avatar supplies the images,
// and an empty profile falls back to the shared placeholder art.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type nativePlayerInfo struct {
	Name   string `json:"name"`
	Level  int    `json:"level"`
	Face   string `json:"face"`
	Banner string `json:"banner"`
}

func playerInfoStoreKey(game, uid string) string {
	return "profile-player:v1:" + game + ":" + uid
}

func defaultNativePlayerInfo(game string) nativePlayerInfo {
	return nativePlayerInfo{
		Face:   "/common/item/face.webp",
		Banner: "/meta-" + game + "/character/common/imgs/banner.webp",
	}
}

func nativeGenshinPlayerInfo(raw []byte, resourceRoot string) (nativePlayerInfo, error) {
	info := defaultNativePlayerInfo("gs")
	var input struct {
		PlayerInfo *struct {
			Nickname string `json:"nickname"`
			Level    int    `json:"level"`
		} `json:"playerInfo"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return info, fmt.Errorf("decode Genshin player info: %w", err)
	}
	if input.PlayerInfo != nil {
		info.Name = input.PlayerInfo.Nickname
		info.Level = input.PlayerInfo.Level
	}
	return info, nil
}

// nativePlayerInfoWithChars resolves face/banner from the cumulative character
// list, mirroring Player.faceImgs: lodash.keys(player._avatars)[0] is the
// smallest avatar id across the player's known (current and historical)
// characters, not merely the ones in the latest upstream response.
func nativePlayerInfoWithChars(info nativePlayerInfo, game string, chars []any) nativePlayerInfo {
	first := -1
	name := ""
	for _, char := range chars {
		entry, ok := char.(map[string]any)
		if !ok {
			continue
		}
		id := nativeProfileListInt(entry["id"])
		charName, _ := entry["name"].(string)
		if charName == "" {
			continue
		}
		if first < 0 || id < first {
			first, name = id, charName
		}
	}
	if first < 0 {
		return info
	}
	if game == "sr" {
		info.Face = "/meta-sr/character/" + name + "/imgs/face.webp"
		// CharImg.getImgsSr returns the shared banner without a leading slash.
		info.Banner = "meta-sr/character/common/imgs/banner.webp"
	} else {
		info.Face = "/meta-gs/character/" + name + "/imgs/face.webp"
		info.Banner = "/meta-gs/character/" + name + "/imgs/banner.webp"
	}
	return info
}

func nativeStarRailPlayerInfo(raw []byte, resourceRoot string) (nativePlayerInfo, error) {
	info := defaultNativePlayerInfo("sr")
	var input nativeSRRaw
	if err := json.Unmarshal(raw, &input); err != nil {
		return info, fmt.Errorf("decode Star Rail player info: %w", err)
	}
	if input.DetailInfo == nil {
		return info, nil
	}
	info.Name = input.DetailInfo.Nickname
	info.Level = input.DetailInfo.Level
	return info, nil
}

func (p *plugin) readPlayerInfo(ctx context.Context, store sdk.KVStore, game, uid string) (nativePlayerInfo, error) {
	info := defaultNativePlayerInfo(game)
	if store == nil {
		return info, nil
	}
	raw, err := store.Get(ctx, playerInfoStoreKey(game, uid))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return info, nil
	}
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return defaultNativePlayerInfo(game), nil
	}
	if info.Face == "" {
		info.Face = "/common/item/face.webp"
	}
	if info.Banner == "" {
		info.Banner = "/meta-" + game + "/character/common/imgs/banner.webp"
	}
	return info, nil
}
