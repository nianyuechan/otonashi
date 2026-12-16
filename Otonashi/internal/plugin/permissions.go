package plugin

import (
	"sort"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func (p policyState) permissions(evt *event.Event) sdk.Permissions {
	// Masters is always a non-nil slice so a plugin can rely on len() alone
	// (ADR 0029).
	result := sdk.Permissions{Masters: []int64{}}
	if evt.SelfID > 0 && evt.UserID > 0 {
		_, result.IsMaster = p.masters[evt.SelfID][evt.UserID]
	}
	if evt.SelfID > 0 {
		result.Masters = sortedMasterIDs(p.masters[evt.SelfID])
	}
	if evt.MessageType == "group" && evt.GroupID > 0 && (evt.Sender.UserID == 0 || evt.Sender.UserID == evt.UserID) {
		result.IsOwner = evt.Sender.Role == "owner"
		result.IsAdmin = result.IsOwner || evt.Sender.Role == "admin"
	}
	return result
}

// sortedMasterIDs exports one account's master set for plugin use: ascending,
// without non-positive values (ADR 0029). The set already deduplicates.
func sortedMasterIDs(set map[int64]struct{}) []int64 {
	masters := make([]int64, 0, len(set))
	for id := range set {
		if id > 0 {
			masters = append(masters, id)
		}
	}
	sort.Slice(masters, func(i, j int) bool { return masters[i] < masters[j] })
	return masters
}

// Preserve loader.js filtPermission: account masters bypass rule permissions;
// owner/admin restrict group events, and remain unrestricted in private chat.
func permissionDenial(permission sdk.Permission, evt *event.Event, permissions sdk.Permissions) string {
	if permissions.IsMaster {
		return ""
	}
	if permission == sdk.PermissionMaster {
		return "暂无权限，只有主人才能操作"
	}
	if evt.MessageType != "group" && evt.GroupID == 0 {
		return ""
	}
	if permission == sdk.PermissionOwner && !permissions.IsOwner {
		return "暂无权限，只有群主才能操作"
	}
	if permission == sdk.PermissionAdmin && !permissions.IsAdmin {
		return "暂无权限，只有管理员才能操作"
	}
	return ""
}
