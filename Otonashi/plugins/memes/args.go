package memes

// args.go ports the legacy handleArgs switch: a handful of templates accept an
// extra argument (ratio, direction, mode, ...), and every request carries the
// target user's display name for the generator's user_infos block.

import (
	"encoding/json"
	"math/rand"
	"strconv"
	"strings"
)

var (
	memeDirectionMap = map[string]string{"左": "left", "右": "right", "上": "top", "下": "bottom"}
	memePositionMap  = map[string]string{"左": "left", "右": "right", "两边": "both"}
	memeAlwaysModes  = map[string]string{"": "normal", "循环": "loop", "套娃": "circle"}
)

// buildMemeArgs returns the JSON document sent as the "args" form field.
func buildMemeArgs(key, arg, userName string) string {
	args := make(map[string]any, 3)
	switch key {
	case "look_flat":
		ratio, err := strconv.Atoi(arg)
		if err != nil || ratio == 0 {
			ratio = 2
		}
		args["ratio"] = ratio
	case "crawl":
		number, err := strconv.Atoi(arg)
		if err != nil || number == 0 {
			number = rand.Intn(92) + 1
		}
		args["number"] = number
	case "symmetric":
		direction, ok := memeDirectionMap[strings.TrimSpace(arg)]
		if !ok {
			direction = "left"
		}
		args["direction"] = direction
	case "petpet", "jiji_king", "kirby_hammer":
		args["circle"] = strings.HasPrefix(arg, "圆")
	case "my_friend":
		name := arg
		if name == "" {
			name = strings.Trim(userName, "@")
		}
		args["name"] = name
	case "looklook":
		args["mirror"] = arg == "翻转"
	case "always":
		mode, ok := memeAlwaysModes[arg]
		if !ok {
			mode = "normal"
		}
		args["mode"] = mode
	case "gun", "bubble_tea":
		position, ok := memePositionMap[strings.TrimSpace(arg)]
		if !ok {
			position = "right"
		}
		args["position"] = position
	}
	args["user_infos"] = []map[string]string{{
		"name":   strings.Trim(userName, "@"),
		"gender": "unknown",
	}}
	data, err := json.Marshal(args)
	if err != nil {
		// The map only contains strings, booleans and ints, so marshalling cannot
		// fail; keep a valid document even if that invariant ever changes.
		return `{"user_infos":[{"name":"","gender":"unknown"}]}`
	}
	return string(data)
}
