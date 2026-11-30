package memes

// groups.go organizes the available corpus into a small set of useful browsing
// categories. Raw tags alone are not enough: most official templates have no
// tags, while many tagged works contain only one or two available templates.
// Untagged templates are classified by key; tags then keep franchise templates
// together without recreating those tiny buckets.

import "sort"

const (
	memeGroupAnime       = "动漫游戏"
	memeGroupCharacters  = "萌宠角色"
	memeGroupInternet    = "网络名梗"
	memeGroupInteraction = "头像互动"
	memeGroupText        = "文字标语"
	memeGroupEffects     = "动效变形"
	memeGroupDaily       = "日常吐槽"
	memeGroupOther       = "其他"
)

// MemeGroup is one business category on the list card.
type MemeGroup struct {
	Name    string
	Entries []*memeEntry
}

// Explicit keys take precedence over tags so generic actions such as 火柴人
// dancing stay in their use-case bucket. Character-specific templates not
// listed here fall through to their tags.
var memeGroupKeySets = []struct {
	name string
	keys []string
}{
	{memeGroupAnime, []string{
		"ace_attorney_dialog", "acg_entrance", "genshin_start", "jiamianqishi",
		"mihoyo", "nijika_holdsign", "osu", "p5letter",
	}},
	{memeGroupCharacters, []string{
		"clauvio_twist", "dinosaur", "dog_dislike", "find_chips", "gorilla_throw",
		"psyduck", "spider", "this_chicken",
	}},
	{memeGroupInternet, []string{
		"alipay", "chanshenzi", "clown", "clown_mask", "cyan", "dianzhongdian",
		"dog_of_vtb", "douyin", "emperor_dragon", "father_work", "google",
		"google_captcha", "guichu", "incivilization", "intel_inside", "jiji_king",
		"jiubingfufa", "lim_x_0", "maikease", "nihaosaoa", "nokia", "out",
		"panda_dragon_figure", "pornhub", "qiegewala", "shishilani", "shuifandui",
		"steam_message", "subject3", "tomb_yeah", "wangjingze", "wechat_pay",
		"weisuoyuwei", "wujing", "wunian", "wuyage", "yalidaye", "yeshu",
		"youtube", "zengxiaoxian",
	}},
	{memeGroupInteraction, []string{
		"alike", "anti_kidnap", "applaud", "ask", "beat_head", "beat_up", "bite", "bubble_tea",
		"chase_train", "china_flag", "confuse", "cover_face", "crawl", "decent_kiss",
		"dont_go_near", "dont_press", "dont_touch", "eat", "fanatic", "fencing",
		"fill_head", "flick", "follow", "garbage", "gun", "hammer", "hit_screen",
		"hold_tight", "hug", "hug_leg", "imprison", "jiujiu", "kick_ball", "kiss",
		"learn", "let_me_in", "lick_candy", "listen_music", "look_this_icon",
		"make_friend", "paint", "pass_the_buck", "pat", "petpet", "pinch",
		"play_basketball", "play_game", "police", "police1", "pound", "prpr", "punch",
		"raise_image", "raise_sign", "read_book", "remote_control", "rip", "rip_angrily",
		"rip_clothes", "rub", "run", "scratch_head", "shake_head", "shock", "shutup",
		"sit_still", "slap", "smash", "speechless", "stare_at_you", "step_on", "stew",
		"suck", "taunt", "telescope", "thermometer_gun", "think_what", "throw",
		"throw_gif", "thump", "tightly", "together", "trolley", "wooden_fish", "worship",
	}},
	{memeGroupText, []string{
		"5000choyen", "always_like", "bad_news", "call_110", "certificate", "coupon",
		"divorce", "good_news", "high_EQ", "interview", "little_angel", "love_you",
		"luoyonghao_say", "luxun_say", "marriage", "murmur", "my_friend", "my_wife",
		"need", "note_for_leave", "perfect", "repeat", "safe_sense", "saimin_app",
		"slogan", "sold_out", "support", "top_notch", "what_he_wants",
		"what_I_want_to_do", "why_have_hands", "wish_fail", "your_new_years_eve",
		"you_should_call",
	}},
	{memeGroupEffects, []string{
		"always", "ascension", "backflip", "daynight", "fade_away", "flash_blind",
		"flush", "fogging", "funny_mirror", "jump", "kaleidoscope", "left_right_jump",
		"loading", "look_flat", "loop", "meteor", "no_response", "pixelate", "potato",
		"printing", "pyramid", "rise_dead", "roll", "rotate_3d", "scratchcard", "scroll",
		"sphere_rotate", "stickman_dancing", "swirl_turn", "symmetric", "trance", "turn",
		"twist", "upside_down", "vibrate", "washer", "wave", "windmill_turn",
	}},
	{memeGroupDaily, []string{
		"abstinence", "addiction", "add_chaos", "back_to_work", "blood_pressure",
		"hold_grudge", "mourning", "not_call_me", "overtime", "time_to_go", "wakeup",
	}},
}

var memeCharacterTags = map[string]bool{
	"猫猫虫": true, "咖波": true, "猫和老鼠": true, "杰瑞": true, "汤姆": true, "星之卡比": true,
}

// Groups returns business groups sorted by descending size, with 其他 last.
func (ix *memeIndex) Groups() []MemeGroup {
	byName := make(map[string]*MemeGroup)
	get := func(name string) *MemeGroup {
		group, ok := byName[name]
		if !ok {
			group = &MemeGroup{Name: name}
			byName[name] = group
		}
		return group
	}
	keyOwner := make(map[string]string)
	for _, set := range memeGroupKeySets {
		for _, key := range set.keys {
			keyOwner[key] = set.name
		}
	}
	for _, entry := range ix.entries {
		name := keyOwner[entry.Key]
		if name == "" {
			for _, tag := range entry.Tags {
				if memeCharacterTags[tag] {
					name = memeGroupCharacters
					break
				}
			}
		}
		if name == "" && len(entry.Tags) > 0 {
			name = memeGroupAnime
		}
		if name == "" {
			name = memeGroupOther
		}
		group := get(name)
		group.Entries = append(group.Entries, entry)
	}
	groups := make([]MemeGroup, 0, len(byName))
	for _, group := range byName {
		sort.Slice(group.Entries, func(i, j int) bool { return group.Entries[i].Key < group.Entries[j].Key })
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Name == memeGroupOther {
			return false
		}
		if groups[j].Name == memeGroupOther {
			return true
		}
		if len(groups[i].Entries) != len(groups[j].Entries) {
			return len(groups[i].Entries) > len(groups[j].Entries)
		}
		return groups[i].Name < groups[j].Name
	})
	return groups
}
