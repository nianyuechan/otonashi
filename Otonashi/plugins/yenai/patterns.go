package yenai

import "regexp"

var (
	sendGroupPattern   = regexp.MustCompile(`^#椰奶发送群\s+(\d+)\s+([\s\S]+)$`)
	sendPrivatePattern = regexp.MustCompile(`^#椰奶发送好友\s+(\d+)\s+([\s\S]+)$`)
	forwardPattern     = regexp.MustCompile(`^#椰奶转发\s+(群|好友)\s+(\d+)\s+([\s\S]+)$`)
	pokePattern        = regexp.MustCompile(`^#椰奶戳(?:群)?\s+(\d+)(?:\s+(\d+))?\s*$`)
	requestPattern     = regexp.MustCompile(`^#椰奶申请(?:\s+(\d+))?\s*$`)
	membersPattern     = regexp.MustCompile(`^#椰奶成员\s+(\d+)(?:\s+(\d+))?\s*$`)
	memberPattern      = regexp.MustCompile(`^#椰奶成员信息\s+(\d+)\s+(\d+)\s*$`)
	allowAddPattern    = regexp.MustCompile(`^#椰奶许可\s+(用户|群)\s+(\d+)\s*$`)
	allowRemovePattern = regexp.MustCompile(`^#椰奶移除\s+(用户|群)\s+(\d+)\s*$`)
)

func regexpFor(kind string) *regexp.Regexp {
	if kind == "private" {
		return sendPrivatePattern
	}
	return sendGroupPattern
}
