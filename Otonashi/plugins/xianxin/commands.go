package xianxin

import (
	"regexp"
	"strconv"
	"strings"
)

// Command patterns. Every command accepts an optional leading "#" and matches
// text segments only (pluginkit.CommandText), mirroring the upstream shorthand.
const (
	cosListPattern    = `(?i)^#?cos\s*(dby)?\s*(\d+)?$`
	cosSearchPattern  = `(?i)^#?cos\s*(dby)?\s+(\S.*?)\s*$`
	cosDetailPattern  = `(?i)^#?cos\s*(dby)?\s*(\d+)?\s*详情$`
	acgnListPattern   = `(?i)^#?同人\s*(\d+)?$`
	acgnSearchPattern = `(?i)^#?同人\s+(\S.*?)\s*$`
	acgnDetailPattern = `(?i)^#?同人\s*(\d+)?\s*详情$`
	hotPattern        = `(?i)^#?热门话题\s*(\d+)?$`
	wikiPattern       = `(?i)^#?wiki(?:\s+(\S.*?))?\s*$`
	strategyPattern   = `(?i)^#?攻略(?:\s+(\S.*?))?\s*$`
	mapPattern        = `(?i)^#?大地图(?:\s+(\S.*?))?\s*$`
)

var (
	cosListRe    = regexp.MustCompile(cosListPattern)
	cosSearchRe  = regexp.MustCompile(cosSearchPattern)
	cosDetailRe  = regexp.MustCompile(cosDetailPattern)
	acgnListRe   = regexp.MustCompile(acgnListPattern)
	acgnSearchRe = regexp.MustCompile(acgnSearchPattern)
	acgnDetailRe = regexp.MustCompile(acgnDetailPattern)
	hotRe        = regexp.MustCompile(hotPattern)
	wikiRe       = regexp.MustCompile(wikiPattern)
	strategyRe   = regexp.MustCompile(strategyPattern)
	mapRe        = regexp.MustCompile(mapPattern)
)

const (
	commandCosList    = "cos_list"
	commandCosSearch  = "cos_search"
	commandCosDetail  = "cos_detail"
	commandAcgnList   = "acgn_list"
	commandAcgnSearch = "acgn_search"
	commandAcgnDetail = "acgn_detail"
	commandHot        = "hot"
	commandWiki       = "wiki"
	commandStrategy   = "strategy"
	commandMap        = "map"
)

type parsedCommand struct {
	kind       string
	variant    string
	keyword    string
	index      int
	hasIndex   bool
	validIndex bool
}

// parseCommand resolves one message text into a command. Detail commands are
// checked before the list/search forms so overlapping prefixes cannot steal a
// 详情 request.
func parseCommand(text string) (parsedCommand, bool) {
	text = strings.TrimSpace(text)
	if m := cosDetailRe.FindStringSubmatch(text); m != nil {
		index, hasIndex, valid := parseIndex(m[2])
		return parsedCommand{kind: commandCosDetail, variant: variantOf(m[1]), index: index, hasIndex: hasIndex, validIndex: valid}, true
	}
	if m := acgnDetailRe.FindStringSubmatch(text); m != nil {
		index, hasIndex, valid := parseIndex(m[1])
		return parsedCommand{kind: commandAcgnDetail, variant: "acgn", index: index, hasIndex: hasIndex, validIndex: valid}, true
	}
	if m := cosListRe.FindStringSubmatch(text); m != nil {
		index, hasIndex, valid := parseIndex(m[2])
		return parsedCommand{kind: commandCosList, variant: variantOf(m[1]), index: index, hasIndex: hasIndex, validIndex: valid}, true
	}
	if m := cosSearchRe.FindStringSubmatch(text); m != nil {
		keyword := strings.TrimSpace(m[2])
		if keyword != "" {
			return parsedCommand{kind: commandCosSearch, variant: variantOf(m[1]), keyword: keyword}, true
		}
	}
	if m := acgnListRe.FindStringSubmatch(text); m != nil {
		index, hasIndex, valid := parseIndex(m[1])
		return parsedCommand{kind: commandAcgnList, variant: "acgn", index: index, hasIndex: hasIndex, validIndex: valid}, true
	}
	if m := acgnSearchRe.FindStringSubmatch(text); m != nil {
		keyword := strings.TrimSpace(m[1])
		if keyword != "" {
			return parsedCommand{kind: commandAcgnSearch, variant: "acgn", keyword: keyword}, true
		}
	}
	if m := hotRe.FindStringSubmatch(text); m != nil {
		index, hasIndex, valid := parseIndex(m[1])
		return parsedCommand{kind: commandHot, index: index, hasIndex: hasIndex, validIndex: valid}, true
	}
	if m := wikiRe.FindStringSubmatch(text); m != nil {
		return parsedCommand{kind: commandWiki, keyword: strings.TrimSpace(m[1])}, true
	}
	if m := strategyRe.FindStringSubmatch(text); m != nil {
		return parsedCommand{kind: commandStrategy, keyword: strings.TrimSpace(m[1])}, true
	}
	if m := mapRe.FindStringSubmatch(text); m != nil {
		return parsedCommand{kind: commandMap, keyword: strings.TrimSpace(m[1])}, true
	}
	return parsedCommand{}, false
}

func variantOf(match string) string {
	if strings.EqualFold(match, "dby") {
		return "dby"
	}
	return "ys"
}

func parseIndex(raw string) (int, bool, bool) {
	if raw == "" {
		return 0, false, false
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, true, false
	}
	return value, true, true
}
