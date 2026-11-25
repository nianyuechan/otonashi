package onebotv11

import "testing"

func TestDecodeNoticeMemberRequiresMatchingIdentity(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_decrease","self_id":10,"group_id":100,"user_id":20,"member":{"user_id":20,"nickname":"退群昵称","card":"退群名片","card_old":"退群旧名片"}}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.UserID != 20 || evt.Sender.Nickname != "退群昵称" ||
		evt.Sender.Card != "退群名片" || evt.Sender.CardOld != "退群旧名片" {
		t.Fatalf("notice sender = %+v", evt.Sender)
	}
}

func TestDecodeNoticeIgnoresMismatchedMemberAndSender(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_decrease","self_id":10,"group_id":100,"user_id":20,"sender":{"user_id":21,"nickname":"别人的昵称"},"member":{"user_id":21,"nickname":"另一个成员","card":"另一张名片","card_old":"另一张旧名片"}}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.UserID != 0 || evt.Sender.Nickname != "" || evt.Sender.Card != "" || evt.Sender.CardOld != "" {
		t.Fatalf("mismatched notice identity leaked into sender: %+v", evt.Sender)
	}
}

func TestDecodeMinimalNoticeKeepsEmptySender(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_increase","sub_type":"approve","self_id":10,"group_id":100,"user_id":20,"operator_id":10}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.UserID != 0 || evt.Sender.Nickname != "" || evt.Sender.CardOld != "" {
		t.Fatalf("minimal notice sender = %+v", evt.Sender)
	}
	if evt.UserID != 20 || evt.GroupID != 100 {
		t.Fatalf("minimal notice ids = user %d group %d", evt.UserID, evt.GroupID)
	}
}

// A root sender without user_id cannot lend its nickname or old card to the
// member identity that happens to match the event subject. Only the verified
// member fields are usable.
func TestDecodeNoticeRebuildsSenderFromVerifiedMember(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_decrease","self_id":10,"group_id":100,"user_id":20,"sender":{"nickname":"unbound-name","card_old":"unbound-card"},"member":{"user_id":20,"nickname":"verified-name","card":"verified-card","card_old":"verified-old-card"}}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.UserID != 20 || evt.Sender.Nickname != "verified-name" ||
		evt.Sender.Card != "verified-card" || evt.Sender.CardOld != "verified-old-card" {
		t.Fatalf("sender = %+v", evt.Sender)
	}
	if evt.Sender.Nickname == "unbound-name" || evt.Sender.CardOld == "unbound-card" {
		t.Fatalf("unidentified root sender name was bound to the member: %+v", evt.Sender)
	}
}

// Without a member record the unidentified root sender keeps no name at all,
// so notice handlers fall back to the numeric id.
func TestDecodeNoticeDropsUnidentifiedSenderWithoutMember(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_decrease","self_id":10,"group_id":100,"user_id":20,"sender":{"nickname":"unbound-name","card_old":"unbound-card"}}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.UserID != 0 || evt.Sender.Nickname != "" || evt.Sender.Card != "" || evt.Sender.CardOld != "" {
		t.Fatalf("unidentified sender kept a name: %+v", evt.Sender)
	}
}

// A root sender whose own user_id matches keeps its own display fields even
// when the member record disagrees; member data only fills empty fields.
func TestDecodeNoticeMatchingSenderKeepsItsNames(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_decrease","self_id":10,"group_id":100,"user_id":20,"sender":{"user_id":20,"nickname":"root-name","card":"root-card","card_old":"root-old"},"member":{"user_id":20,"nickname":"member-name","card":"member-card","card_old":"member-old"}}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.Nickname != "root-name" || evt.Sender.Card != "root-card" || evt.Sender.CardOld != "root-old" {
		t.Fatalf("matching sender = %+v", evt.Sender)
	}
}

func TestDecodeNoticeIdentifiedSenderFillsGapsFromMember(t *testing.T) {
	raw := []byte(`{"post_type":"notice","notice_type":"group_decrease","self_id":10,"group_id":100,"user_id":20,"sender":{"user_id":20,"nickname":"root-name"},"member":{"user_id":20,"nickname":"member-name","card":"member-card","card_old":"member-old"}}`)
	evt, err := DecodeEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if evt.Sender.Nickname != "root-name" || evt.Sender.Card != "member-card" || evt.Sender.CardOld != "member-old" {
		t.Fatalf("gap-filled sender = %+v", evt.Sender)
	}
}
