package gamecalendar

import "time"

// Game identifies one of the supported HoYoverse CN public announcement feeds.
type Game string

const (
	GameGenshin  Game = "genshin"
	GameStarRail Game = "starrail"
	GameZZZ      Game = "zzz"
)

// allGames is the fixed display ordering for aggregate calendars.
var allGames = []Game{GameGenshin, GameStarRail, GameZZZ}

// Label returns the human-readable game name.
func (g Game) Label() string {
	switch g {
	case GameGenshin:
		return "原神"
	case GameStarRail:
		return "崩坏：星穹铁道"
	case GameZZZ:
		return "绝区零"
	default:
		return string(g)
	}
}

// ShortLabel returns a compact badge name suitable for pills and overview headers.
func (g Game) ShortLabel() string {
	switch g {
	case GameGenshin:
		return "原神"
	case GameStarRail:
		return "星铁"
	case GameZZZ:
		return "绝区零"
	default:
		return string(g)
	}
}

// BadgeClass returns the CSS modifier class for a game badge.
func (g Game) BadgeClass() string {
	switch g {
	case GameGenshin:
		return "genshin"
	case GameStarRail:
		return "starrail"
	case GameZZZ:
		return "zzz"
	default:
		return "default"
	}
}

// EventKind distinguishes gacha banners from timed events.
type EventKind string

const (
	KindBanner EventKind = "banner"
	KindEvent  EventKind = "event"
)

// EventStatus represents an announcement's lifecycle relative to now.
type EventStatus string

const (
	StatusEndingSoon EventStatus = "ending_soon"
	StatusActive     EventStatus = "active"
	StatusUpcoming   EventStatus = "upcoming"
	StatusEnded      EventStatus = "ended"
)

// StatusLabel returns the compact Chinese status pill label.
func (s EventStatus) Label() string {
	switch s {
	case StatusEndingSoon:
		return "即将结束"
	case StatusActive:
		return "进行中"
	case StatusUpcoming:
		return "即将开启"
	default:
		return "已结束"
	}
}

// StatusClass returns the CSS class suffix for a status pill.
func (s EventStatus) CSSClass() string {
	switch s {
	case StatusEndingSoon:
		return "ending"
	case StatusActive:
		return "active"
	case StatusUpcoming:
		return "upcoming"
	default:
		return "ended"
	}
}

// annListResponse mirrors the public CN getAnnList JSON envelope.
type annListResponse struct {
	Retcode int    `json:"retcode"`
	Message string `json:"message"`
	Data    struct {
		List    []annCategory     `json:"list"`
		PicList []annPictureGroup `json:"pic_list"`
	} `json:"data"`
}

type annCategory struct {
	TypeID    int       `json:"type_id"`
	TypeLabel string    `json:"type_label"`
	List      []annItem `json:"list"`
}

// annPictureGroup and annPictureTypeGroup mirror data.pic_list. Star Rail
// publishes its current character/light-cone warp banners and limited events
// in these featured picture groups rather than in data.list.
type annPictureGroup struct {
	TypeID    int                   `json:"type_id"`
	TypeLabel string                `json:"type_label"`
	TypeList  []annPictureTypeGroup `json:"type_list"`
}

type annPictureTypeGroup struct {
	PicType int       `json:"pic_type"`
	List    []annItem `json:"list"`
}

type annItem struct {
	AnnID     int64  `json:"ann_id"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle"`
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	TypeLabel string `json:"type_label"`
	TagLabel  string `json:"tag_label"`
	PicType   int    `json:"pic_type"`
}

// CalendarEvent is a classified, time-evaluated announcement entry.
type CalendarEvent struct {
	ID            int64
	Game          Game
	Kind          EventKind
	Status        EventStatus
	Title         string
	Subtitle      string
	Tag           string
	StartTime     time.Time
	EndTime       time.Time
	DateRange     string
	RemainingText string
	Progress      int
}

// GameCalendar holds the evaluated banner and event lists for a single game.
type GameCalendar struct {
	Game        Game
	Banners     []CalendarEvent
	Events      []CalendarEvent
	BannerCount int
	EventCount  int
	EndingSoon  int
	Degraded    bool
	ErrReason   string
}

// AggregateCalendar combines all three games for the overview view.
type AggregateCalendar struct {
	GeneratedAt time.Time
	Games       []GameCalendar
	BannerCount int
	EventCount  int
	EndingSoon  int
	AnyDegraded bool
}
