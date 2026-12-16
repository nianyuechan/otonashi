package deer_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	renderclient "github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/deer"
)

type deerRenderSmokeCase struct {
	Name    string               `json:"name"`
	Request renderclient.Request `json:"request"`
}

func deerSmokeBackground(t *testing.T, _ context.Context, _ deer.BackgroundImageRequest) deer.BackgroundImage {
	t.Helper()
	original, err := os.ReadFile(filepath.Join("..", "logier", "assets", "sign-illustration.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	return deer.BackgroundImage{
		URI:          "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(original),
		Original:     original,
		OriginalMIME: "image/jpeg",
	}
}

// TestCaptureDeerRenderRequests exports the exact HTML produced by the real
// deer handlers. TestChromedpSmoke in go-render consumes the file with a real
// Edge/Chromium process; it does not start a bot or touch a real account.
func TestCaptureDeerRenderRequests(t *testing.T) {
	output := os.Getenv("DEER_RENDER_SMOKE_REQUESTS")
	if output == "" {
		t.Skip("set DEER_RENDER_SMOKE_REQUESTS to export real deer render requests")
	}
	cases := make([]deerRenderSmokeCase, 0, 12)
	appendCase := func(name string, request sdk.RenderRequest) {
		t.Helper()
		if strings.TrimSpace(request.HTML) == "" {
			t.Fatalf("%s produced empty HTML", name)
		}
		if request.Options.Width != 700 || request.Options.DeviceScaleFactor != 2 ||
			request.Options.WaitUntil != sdk.WaitDocumentStable || request.Options.WaitSelector != "#ready" ||
			!request.Options.OmitBackground {
			t.Fatalf("%s render options = %+v", name, request.Options)
		}
		if !strings.Contains(request.HTML, `id="ready"`) {
			t.Fatalf("%s wait selector %q has no matching ready node", name, request.Options.WaitSelector)
		}
		if strings.Contains(request.HTML, "http://") || strings.Contains(request.HTML, "https://") {
			t.Fatalf("%s HTML contains a public-network resource", name)
		}
		if strings.Contains(request.HTML, "<img") || strings.Contains(request.HTML, "@import") {
			t.Fatalf("%s HTML contains an external asset", name)
		}
		cases = append(cases, deerRenderSmokeCase{
			Name: name,
			Request: renderclient.Request{
				HTML: request.HTML,
				Options: renderclient.RenderOptions{
					Width:             request.Options.Width,
					Height:            request.Options.Height,
					DeviceScaleFactor: request.Options.DeviceScaleFactor,
					TimeoutMS:         int(request.Options.Timeout / time.Millisecond),
					WaitUntil:         request.Options.WaitUntil,
					WaitSelector:      request.Options.WaitSelector,
					OmitBackground:    request.Options.OmitBackground,
				},
			},
		})
	}

	// Ordinary November calendar with an inline illustration: Sunday-start month,
	// six rows, a zero day, a single day and a multi-count day.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		clock := newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
		harness := newDeerHarnessWithOptions(t, deer.Options{Now: clock.Now, BackgroundImageWithOrigin: func(ctx context.Context, request deer.BackgroundImageRequest) deer.BackgroundImage {
			return deerSmokeBackground(t, ctx, request)
		}}, renderer, nil)
		harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{"20":{"days":{"1":0,"2":1,"16":2}}}}`)
		harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
		request := renderer.last()
		if !strings.Contains(request.HTML, `url("data:image/jpeg;base64,`) || strings.Contains(request.HTML, `class="backdrop fallback"`) {
			t.Fatal("illustrated calendar did not use its inline backdrop")
		}
		appendCase("deer-calendar-normal", request)
	}

	// A four-row empty February: the user has a real month record with zero
	// counts, so 看鹿 renders the empty card instead of the no-record text reply.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		clock := newDeerClock(time.Date(2021, 2, 15, 10, 0, 0, 0, time.Local))
		harness := newDeerHarness(t, clock, renderer, nil, nil, nil)
		harness.seedMonth(10, "2021-02", `{"version":1,"month":"2021-02","users":{"20":{"days":{}}}}`)
		harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
		request := renderer.last()
		if strings.Contains(request.HTML, `<div class="count`) || !strings.Contains(request.HTML, `class="backdrop fallback"`) {
			t.Fatal("empty calendar did not preserve the zero-count gradient card")
		}
		appendCase("deer-calendar-four-week", request)
	}

	// Leap-year February: five rows because 29 days cannot fit four rows.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		clock := newDeerClock(time.Date(2028, 2, 15, 10, 0, 0, 0, time.Local))
		harness := newDeerHarness(t, clock, renderer, nil, nil, nil)
		harness.seedMonth(10, "2028-02", `{"version":1,"month":"2028-02","users":{"20":{"days":{"1":1,"29":3}}}}`)
		harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
		appendCase("deer-calendar-leap-february", renderer.last())
	}

	// Six-row month with 0 / 1 / 99 / 100 counts. x99+ only changes the label.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		clock := newDeerClock(time.Date(2026, 8, 15, 10, 0, 0, 0, time.Local))
		harness := newDeerHarness(t, clock, renderer, nil, nil, nil)
		harness.seedMonth(10, "2026-08", `{"version":1,"month":"2026-08","users":{"20":{"days":{"1":0,"2":1,"3":99,"4":100,"20":2}}}}`)
		harness.send(deerGroupEvent(10, 100, 20, "看鹿"))
		appendCase("deer-calendar-six-week", renderer.last())
	}

	// A long group card must use the compact truncated style without pushing the
	// footer out of the 700 CSS px card.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		clock := newDeerClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local))
		harness := newDeerHarness(t, clock, renderer, nil, nil, nil)
		event := deerGroupEvent(10, 100, 20, "鹿")
		event.Sender.Card = strings.Repeat("超长群名片", 8)
		event.Sender.Nickname = event.Sender.Card
		harness.send(event)
		appendCase("deer-calendar-long-name", renderer.last())
	}

	boardMembers := []sdk.GroupMemberInfo{
		{UserID: 1, Card: "名片1"},
		{UserID: 2, Nickname: "昵称2"},
		{UserID: 3, Card: "名片3"},
		{UserID: 4, Card: "名片4"},
		{UserID: 5, Card: "名片5"},
	}
	boardRecord := `{"version":1,"month":"2026-11","users":{
		"1":{"days":{"1":5}},
		"2":{"days":{"1":5}},
		"3":{"days":{}},
		"4":{"days":{"1":2}},
		"5":{"days":{"1":1}}
	}}`
	// Ordinary descending board, five participants, zero-total member included.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		querier := &deerFakeQuerier{members: boardMembers}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedMonth(10, "2026-11", boardRecord)
		harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
		appendCase("deer-board-normal", renderer.last())
	}

	// Ascending board with the same authoritative month record.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		querier := &deerFakeQuerier{members: boardMembers}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedMonth(10, "2026-11", boardRecord)
		harness.send(deerGroupEvent(10, 100, 20, "戒鹿榜"))
		appendCase("deer-board-reverse", renderer.last())
	}

	// More than twenty participants: the card must state the full count and the
	// displayed range, and the longest member name must not overflow its row.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		members := make([]sdk.GroupMemberInfo, 0, 25)
		users := strings.Builder{}
		for index := 1; index <= 25; index++ {
			if index > 1 {
				users.WriteString(",")
			}
			name := fmt.Sprintf("名片%d", index)
			if index == 25 {
				name = strings.Repeat("超长成员名", 20)
			}
			fmt.Fprintf(&users, `"%d":{"days":{"1":%d}}`, index, index)
			members = append(members, sdk.GroupMemberInfo{UserID: int64(index), Card: name})
		}
		querier := &deerFakeQuerier{members: members}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedMonth(10, "2026-11", `{"version":1,"month":"2026-11","users":{`+users.String()+`}}`)
		harness.send(deerGroupEvent(10, 100, 20, "鹿榜"))
		appendCase("deer-board-over-20-long-name", renderer.last())
	}

	// Friend list cards: an ordinary group view and a >20 long-name view.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
			{UserID: 20, Card: "名片20"},
			{UserID: 21, Card: "名片21"},
			{UserID: 22, Card: "名片22"},
		}}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21,22]}`)
		harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
		appendCase("deer-friends-normal", renderer.last())
	}
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		members := make([]sdk.GroupMemberInfo, 0, 25)
		trusted := make([]string, 0, 25)
		for index := 1; index <= 25; index++ {
			userID := int64(200 + index)
			name := fmt.Sprintf("名片%d", index)
			if index == 1 {
				name = strings.Repeat("超长鹿友名", 20)
			}
			members = append(members, sdk.GroupMemberInfo{UserID: userID, Card: name})
			trusted = append(trusted, fmt.Sprint(userID))
		}
		querier := &deerFakeQuerier{members: members}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[`+strings.Join(trusted, ",")+`]}`)
		harness.send(deerGroupEvent(10, 100, 20, "我的鹿友"))
		appendCase("deer-friends-over-20-long-name", renderer.last())
	}

	// Help success renders the target's shared month card; the long-name case
	// proves the status label truncates instead of pushing the calendar out.
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
			{UserID: 20, Card: "名片20"},
			{UserID: 21, Card: "名片21"},
		}}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
		harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
		appendCase("deer-help-success", renderer.last())
	}
	{
		renderer := &deerFakeRenderer{image: []byte{0x89, 'P', 'N', 'G'}}
		longName := strings.Repeat("超长鹿友名", 20)
		querier := &deerFakeQuerier{members: []sdk.GroupMemberInfo{
			{UserID: 20, Card: longName},
			{UserID: 21, Card: "名片21"},
		}}
		harness := newDeerHarness(t, nil, renderer, querier, nil, nil)
		harness.seedFriends(10, 20, `{"version":1,"owner":20,"trusted":[21]}`)
		harness.send(deerGroupEvent(10, 100, 21, "帮鹿20"))
		appendCase("deer-help-long-name", renderer.last())
	}

	if len(cases) != 12 {
		t.Fatalf("captured %d deer fixtures, want the stable 12-case set", len(cases))
	}
	payload, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("captured %d real deer render requests at %s", len(cases), output)
}
