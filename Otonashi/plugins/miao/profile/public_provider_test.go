package profile

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type publicRoundTripFunc func(*http.Request) (*http.Response, error)

func (f publicRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestPublicProviderFetchesOriginalEndpoints(t *testing.T) {
	for _, test := range []struct {
		source    string
		wantURL   string
		wantAgent string
		response  string
	}{
		{source: "enka", wantURL: "https://enka.network/api/uid/100000001", wantAgent: "Miao-Plugin/3.1", response: `{"playerInfo":{}}`},
		{source: "mgg", wantURL: "https://profile.microgg.cn/api/uid/100000001", wantAgent: "Miao-Plugin/3.1", response: `{"playerInfo":{}}`},
		{source: "homo", wantURL: "https://api.mihomo.me/sr_info/100000002", wantAgent: "Miao-Plugin/3.1", response: `{"detailInfo":{}}`},
		{source: "enkaHSR", wantURL: "https://enka.network/api/hsr/uid/100000002", wantAgent: "Miao-Plugin/3.1", response: `{"detailInfo":{}}`},
	} {
		t.Run(test.source, func(t *testing.T) {
			var got *http.Request
			provider := &publicProvider{client: &http.Client{Transport: publicRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				got = request
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(test.response)), Header: http.Header{}}, nil
			})}}
			uid := "100000001"
			if test.source == "homo" || test.source == "enkaHSR" {
				uid = "100000002"
			}
			raw, err := provider.fetchPublicRaw(context.Background(), test.source, uid)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != test.response {
				t.Fatalf("raw = %s", raw)
			}
			if got.URL.String() != test.wantURL {
				t.Fatalf("URL = %q, want %q", got.URL, test.wantURL)
			}
			if got.Header.Get("User-Agent") != test.wantAgent {
				t.Fatalf("User-Agent = %q, want %q", got.Header.Get("User-Agent"), test.wantAgent)
			}
		})
	}
}

func TestPublicProviderAppliesRequestAndFetchBudgets(t *testing.T) {
	provider := &publicProvider{client: &http.Client{Transport: publicRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		deadline, ok := request.Context().Deadline()
		if !ok {
			t.Fatal("custom HTTP client removed the upstream deadline")
		}
		if remaining := time.Until(deadline); remaining > publicProfileTimeout {
			t.Fatalf("upstream deadline %v exceeds the per-request budget %v", remaining, publicProfileTimeout)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"playerInfo":{}}`)), Header: http.Header{}}, nil
	})}}
	if _, err := provider.fetchPublicRaw(context.Background(), "enka", "100000001"); err != nil {
		t.Fatal(err)
	}
}

func TestPublicProviderCapsTotalFetchBudgetAcrossSources(t *testing.T) {
	provider := &publicProvider{
		fetchBudget: 120 * time.Millisecond,
		client: &http.Client{Transport: publicRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		})},
	}
	started := time.Now()
	_, _, err := provider.fetchPublicRawCandidates(context.Background(), []string{"homo", "enkaHSR"}, "100000002")
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("both slow sources unexpectedly succeeded")
	}
	if elapsed > time.Second {
		t.Fatalf("failover took %v, want the 120ms total budget to stop both sources", elapsed)
	}
	for _, source := range []string{"homo", "enkaHSR"} {
		if !strings.Contains(err.Error(), source) {
			t.Fatalf("failover error misses %s: %v", source, err)
		}
	}
}

func TestPublicProviderRejectsInvalidUIDAndHTTPError(t *testing.T) {
	provider := &publicProvider{}
	if _, err := provider.fetchPublicRaw(context.Background(), "enka", "bad-uid"); err == nil {
		t.Fatal("invalid UID was accepted")
	}
	provider.client = &http.Client{Transport: publicRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("busy")), Header: http.Header{}}, nil
	})}
	if _, err := provider.fetchPublicRaw(context.Background(), "enka", "100000001"); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("HTTP error = %v", err)
	}
}

func writePublicCharacterCatalog(t *testing.T, root, game, source string) {
	t.Helper()
	path := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-"+game, "character", "data.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolvePublicSourceRejectsInvalidUID(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{}`)
	provider := NewPublicProvider(PublicProviderOptions{ResourceRoot: root}).(*publicProvider)
	if _, err := provider.profileSources(Request{Name: "雷电将军", UID: "x"}); err == nil {
		t.Fatal("invalid UID reached source selection")
	}
}

func TestPublicProviderSelectsOriginalDefaultSources(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{"1408":{"name":"遐蝶"}}`)
	provider := NewPublicProvider(PublicProviderOptions{ResourceRoot: root}).(*publicProvider)
	for _, test := range []struct {
		request Request
		want    []string
	}{
		{request: Request{Name: "雷电将军", UID: "100000001"}, want: []string{"mgg", "enka"}},
		{request: Request{Name: "雷电将军", UID: "610000001"}, want: []string{"enka", "mgg"}},
		{request: Request{Name: "遐蝶", UID: "100000002"}, want: []string{"homo", "enkaHSR"}},
		{request: Request{Name: "遐蝶", UID: "100000002", Game: "sr"}, want: []string{"homo", "enkaHSR"}},
	} {
		got, err := provider.profileSources(test.request)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("profileSources(%+v) = %q, want %q", test.request, got, test.want)
		}
	}
}

func TestPublicProviderRejectsUnfinishedPathsBeforeHTTP(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{"1408":{"name":"遐蝶"}}`)
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		Source:       "mgg",
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("unfinished path reached HTTP")
			return nil, nil
		})},
	})
	for _, test := range []struct {
		request Request
		want    string
	}{
		{request: Request{Name: "其他角色", UID: "100000001", Mode: "profile"}, want: "unknown character"},
	} {
		if _, err := provider.Profile(context.Background(), test.request); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("Profile(%+v) error = %v, want %q", test.request, err, test.want)
		}
	}
}

func TestPublicProviderArtisModeReachesNativeConversion(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{}`)
	writeNativeGSTestFile(t, root, "meta-gs/character/雷电将军/data.json", `{"id":10000052,"name":"雷电将军"}`)
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		Source:       "mgg",
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"avatarInfoList":[]}`)), Header: http.Header{}}, nil
		})},
	})
	_, err := provider.Profile(context.Background(), Request{Name: "雷电将军", UID: "100000001", Mode: "artis"})
	if err == nil || strings.Contains(err.Error(), "not migrated") || !strings.Contains(err.Error(), "absent") {
		t.Fatalf("artis mode did not reach native conversion: %v", err)
	}
}

func TestPublicProviderBuildsStarRailProfileList(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "sr", `{"1407":{"id":1407,"name":"遐蝶","star":5,"elem":"量子","weapon":"记忆"}}`)
	raw := `{"detailInfo":{"uid":100000002,"avatarDetailList":[{"avatarId":1407,"level":80,"rank":2}]}}`
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		Source:       "homo",
		Now:          func() time.Time { return time.Date(2026, time.December, 1, 6, 16, 0, 0, time.Local) },
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw)), Header: http.Header{}}, nil
		})},
	})
	listProvider, ok := provider.(ProfileListProvider)
	if !ok {
		t.Fatal("public provider does not expose ProfileList")
	}
	got, err := listProvider.ProfileList(context.Background(), Request{UID: "100000002", Game: "sr"})
	if err != nil {
		t.Fatal(err)
	}
	chars := got["chars"].([]any)
	if got["uid"] != "100000002" || got["servName"] != "Mihomo" || len(chars) != 1 {
		t.Fatalf("profile list = %#v", got)
	}
	char := chars[0].(map[string]any)
	if char["name"] != "遐蝶" || char["cons"] != 2 || char["isNew"] != 1 {
		t.Fatalf("profile list char = %#v", char)
	}
}

func TestPublicProviderBuildsGenshinProfileList(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"id":10000052,"name":"雷电将军","abbr":"雷神","star":5,"elem":"electro","weapon":"polearm"}}`)
	raw := `{"uid":100000001,"playerInfo":{},"avatarInfoList":[{"avatarId":10000052,"propMap":{"4001":{"val":"90"}},"talentIdList":[1,2]}]}`
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		Source:       "mgg",
		Now:          func() time.Time { return time.Date(2026, time.December, 1, 12, 25, 0, 0, time.Local) },
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw)), Header: http.Header{}}, nil
		})},
	})
	listProvider, ok := provider.(ProfileListProvider)
	if !ok {
		t.Fatal("public provider does not expose ProfileList")
	}
	got, err := listProvider.ProfileList(context.Background(), Request{UID: "100000001", Game: "gs"})
	if err != nil {
		t.Fatal(err)
	}
	chars := got["chars"].([]any)
	if got["uid"] != "100000001" || got["servName"] != "MiniGG-Api" || got["elem"] != "hydro" || len(chars) != 1 {
		t.Fatalf("profile list = %#v", got)
	}
	char := chars[0].(map[string]any)
	if char["name"] != "雷电将军" || char["abbr"] != "雷神" || char["cons"] != 2 || char["isNew"] != 1 {
		t.Fatalf("profile list char = %#v", char)
	}
}

func TestPublicProviderFailsOverAndCoolsTheBrokenSource(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	var mggCalls, enkaCalls int
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(request.URL.Host, "microgg"):
				mggCalls++
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("busy")), Header: http.Header{}}, nil
			case strings.Contains(request.URL.Host, "enka.network"):
				enkaCalls++
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"playerInfo":{}}`)), Header: http.Header{}}, nil
			default:
				t.Fatalf("unexpected endpoint %s", request.URL)
				return nil, nil
			}
		})},
	}).(*publicProvider)
	request := Request{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "profile"}
	payload, err := provider.FetchProfileRaw(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if payload.Source != "enka" || mggCalls != 1 || enkaCalls != 1 {
		t.Fatalf("first failover = source %q, calls mgg=%d enka=%d", payload.Source, mggCalls, enkaCalls)
	}
	if _, err := provider.FetchProfileRaw(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if mggCalls != 1 || enkaCalls != 2 {
		t.Fatalf("cooling did not skip the broken source: mgg=%d enka=%d", mggCalls, enkaCalls)
	}
}

func TestPublicProviderExplicitSourceDoesNotDrift(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"name":"雷电将军"}}`)
	var mggCalls, enkaCalls int
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		Source:       "mgg",
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			if strings.Contains(request.URL.Host, "microgg") {
				mggCalls++
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("busy")), Header: http.Header{}}, nil
			}
			enkaCalls++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
		})},
	}).(*publicProvider)
	_, err := provider.FetchProfileRaw(context.Background(), Request{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "profile"})
	if err == nil {
		t.Fatal("explicit source failure was hidden by a fallback")
	}
	if mggCalls != 1 || enkaCalls != 0 {
		t.Fatalf("explicit source drifted: mgg=%d enka=%d", mggCalls, enkaCalls)
	}
}

func TestPublicProviderLiveNetwork(t *testing.T) {
	if os.Getenv("MIAO_LIVE_NETWORK") != "1" {
		t.Skip("set MIAO_LIVE_NETWORK=1 to query the authorized public profile UIDs")
	}
	resourceRoot := os.Getenv("MIAO_TRSS_ROOT")
	if resourceRoot == "" {
		t.Skip("set MIAO_TRSS_ROOT for live metadata")
	}
	// Real account UIDs stay out of the public repository; operators pass them.
	gsUID := strings.TrimSpace(os.Getenv("MIAO_LIVE_UID_GS"))
	srUID := strings.TrimSpace(os.Getenv("MIAO_LIVE_UID_SR"))
	if gsUID == "" || srUID == "" {
		t.Skip("set MIAO_LIVE_UID_GS and MIAO_LIVE_UID_SR to query the authorized public profile UIDs")
	}
	for _, test := range []struct {
		source string
		uid    string
		name   string
		game   string
	}{
		{source: "mgg", uid: gsUID, name: "雷电将军", game: "gs"},
		{source: "enka", uid: gsUID, name: "雷电将军", game: "gs"},
		{source: "homo", uid: srUID, name: "遐蝶", game: "sr"},
		{source: "enkaHSR", uid: srUID, name: "遐蝶", game: "sr"},
	} {
		t.Run(test.source, func(t *testing.T) {
			provider := NewPublicProvider(PublicProviderOptions{ResourceRoot: resourceRoot, Source: test.source})
			got, err := provider.Profile(context.Background(), Request{Name: test.name, UID: test.uid, Mode: "profile"})
			if err != nil {
				t.Fatalf("live Profile: %v", err)
			}
			data := got["data"].(map[string]any)
			if got["uid"] != test.uid || got["game"] != test.game || data["name"] != test.name {
				t.Fatalf("live identity = %#v / %#v", got, data)
			}
			if got["dmgCalc"] == false || got["artisDetail"] == nil {
				t.Fatalf("live calculations are incomplete")
			}
		})
	}
}

func TestPublicProviderLivePipeline(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	resourceRoot := os.Getenv("MIAO_TRSS_ROOT")
	if evidence == "" || resourceRoot == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE and MIAO_TRSS_ROOT to verify the native public provider pipeline")
	}
	for _, test := range []struct {
		name   string
		source string
		uid    string
		char   string
		game   string
	}{
		{name: "gs-minigg", source: "mgg", uid: "100000001", char: "雷电将军", game: "gs"},
		{name: "gs-enka", source: "enka", uid: "100000001", char: "雷电将军", game: "gs"},
		{name: "sr-mihomo", source: "homo", uid: "100000002", char: "遐蝶", game: "sr"},
		{name: "sr-enkahsr", source: "enkaHSR", uid: "100000002", char: "遐蝶", game: "sr"},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(evidence, "raw", test.name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			expectedRaw, err := os.ReadFile(filepath.Join(evidence, "render-data", test.name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var expected map[string]any
			if err := json.Unmarshal(expectedRaw, &expected); err != nil {
				t.Fatal(err)
			}
			expectedData := expected["data"].(map[string]any)
			now, err := time.ParseInLocation("01-02 15:04", expectedData["updateTime"].(string), time.Local)
			if err != nil {
				t.Fatal(err)
			}
			provider := NewPublicProvider(PublicProviderOptions{
				ResourceRoot: resourceRoot,
				Source:       test.source,
				Now:          func() time.Time { return now },
				HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw))), Header: http.Header{}}, nil
				})},
			})
			got, err := provider.Profile(context.Background(), Request{Name: test.char, UID: test.uid, Mode: "profile"})
			if err != nil {
				t.Fatalf("Profile: %v", err)
			}
			if got["uid"] != test.uid || got["game"] != test.game {
				t.Fatalf("pipeline identity = %#v", got)
			}
			data := got["data"].(map[string]any)
			if data["name"] != test.char || data["dataSource"] != expectedData["dataSource"] {
				t.Fatalf("pipeline data = %#v", data)
			}
		})
	}
}
