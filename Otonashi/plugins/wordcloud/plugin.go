// Package wordcloud collects bounded term frequencies for offline group reports.
package wordcloud

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	PluginID       = "wordcloud"
	Version        = "0.1.0"
	Priority       = 48
	commandPattern = `^\s*[#/]?(今日词云|群词云|本周词云|七日词云|我的词云|个人词云|本周群报|群聊周报|词云帮助)\s*$`
	helpText       = `【音无 · 群聊词云】
#今日词云 / #群词云　今天的热门话题
#本周词云 / #七日词云　近七天群聊词云
#我的词云 / #个人词云　自己在本群近七天的用词（发在群里）
#本周群报 / #群聊周报　热词榜与 24 小时活跃分布
按北京时间统计，词频保留 14 天。`
	busyText = "统计暂时不可用，请稍后再试。"
)

var commandRE = regexp.MustCompile(commandPattern)

// Options injects a clock and a reproducible spiral layout seed.
type Options struct {
	Now  func() time.Time
	Seed int64
}

// New constructs an offline plugin with the system clock.
func New() sdk.Plugin { return NewWithOptions(Options{}) }

// NewWithOptions builds a plugin with a caller-supplied clock and seed.
func NewWithOptions(o Options) sdk.Plugin {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &plugin{now: o.Now, seed: o.Seed}
}

type plugin struct {
	now     func() time.Time
	seed    int64
	mu      sync.RWMutex
	queues  [4]chan job
	workers sync.WaitGroup
	cancel  context.CancelFunc
	dropped atomic.Uint64
}

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: PluginID, Version: Version, Priority: Priority, Description: "群聊词云、个人词云与近七天群聊周报",
		Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender}}
}

func (p *plugin) Register(r sdk.Router) error {
	if r == nil {
		return errors.New("wordcloud: router is required")
	}
	if cardErr != nil {
		return cardErr
	}
	if err := r.Accept(p.accept); err != nil {
		return err
	}
	return r.Rule(sdk.Rule{ID: "wordcloud.report", Event: "message", Permission: sdk.PermissionAll, Pattern: commandPattern, Description: "查看今日、本周、个人词云或群聊周报"}, p.handle)
}

// Only compact deltas and the plugin-scoped store cross the dispatch
// boundary. Each stripe serializes its groups, CAS also protects other hosts.
type job struct {
	delta
	store   sdk.KVStore
	barrier chan struct{}
}

func (p *plugin) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.queues[0] != nil {
		return errors.New("wordcloud: already running")
	}
	workerCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	for i := range p.queues {
		q := make(chan job, 256)
		p.queues[i] = q
		p.workers.Add(1)
		go p.writeLoop(workerCtx, q)
	}
	return nil
}

func (p *plugin) Stop(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel == nil {
		return nil
	}
	// Drain if the runtime is still live. Its storage handle is revoked on
	// cancellation, so pending writes cannot be retried after that point.
	stop := context.AfterFunc(ctx, p.cancel)
	defer stop()
	for i, q := range p.queues {
		if q != nil {
			close(q)
			p.queues[i] = nil
		}
	}
	p.workers.Wait()
	p.cancel()
	p.cancel = nil
	return nil
}

func (p *plugin) lost() {
	if n := p.dropped.Add(1); n&(n-1) == 0 {
		slog.Warn("wordcloud: incomplete statistics", "count", n)
	}
}

func (p *plugin) writeLoop(ctx context.Context, q <-chan job) {
	defer p.workers.Done()
	for {
		var j job
		select {
		case <-ctx.Done():
			return
		case next, ok := <-q:
			if !ok {
				return
			}
			j = next
		}
		if j.barrier != nil {
			close(j.barrier)
			continue
		}
		if ctx.Err() != nil {
			p.lost()
			continue
		}
		write, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		groupErr := j.update(write, j.store, false)
		personalErr := j.update(write, j.store, true)
		cancel()
		if groupErr != nil || personalErr != nil {
			p.lost()
		}
	}
}

func (p *plugin) enqueue(j job) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	q := p.queues[uint64(j.account^j.group)%uint64(len(p.queues))]
	select {
	case q <- j:
		return true
	default:
		return false
	}
}

func eventScope(c *sdk.Context) scope {
	account := c.Runtime.AccountID
	if account <= 0 {
		account = c.Event.SelfID
	}
	return scope{account, c.Event.GroupID}
}

func (p *plugin) accept(ctx context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
	if c == nil || c.Event == nil || c.Store == nil || ctx.Err() != nil {
		return sdk.AcceptNextPlugin, nil
	}
	e, s := c.Event, eventScope(c)
	if e.PostType != "message" || e.MessageType != "group" || s.account <= 0 || s.group <= 0 || e.UserID <= 0 || e.UserID == s.account || e.UserID == e.SelfID {
		return sdk.AcceptNextPlugin, nil
	}
	cfg := configFor(c.Config)
	if !cfg.enabled {
		return sdk.AcceptNextPlugin, nil
	}
	if words, ok := messageTerms(e, cfg.extra); ok {
		if !p.enqueue(job{delta: delta{s, e.UserID, p.now().In(shanghai), words}, store: c.Store}) {
			p.lost()
		}
	}
	return sdk.AcceptNextPlugin, nil
}

func (p *plugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return sdk.Next, nil
	}
	e, s := c.Event, eventScope(c)
	if e.PostType != "message" || e.UserID <= 0 || e.UserID == s.account || e.UserID == e.SelfID {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	text := pluginkit.CommandText(e)
	match := commandRE.FindStringSubmatch(text)
	if !cfg.enabled || match == nil || c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	if e.MessageType == "private" {
		return pluginkit.ReplyText(ctx, c, "请在群聊中使用词云指令。")
	}
	if e.MessageType != "group" || s.account <= 0 || s.group <= 0 {
		return sdk.Next, nil
	}
	command := match[1]
	if command == "词云帮助" {
		return pluginkit.ReplyText(ctx, c, helpText)
	}
	if c.Store == nil {
		return pluginkit.ReplyText(ctx, c, busyText)
	}

	days, user, title := 7, int64(0), "本周词云"
	digest := false
	switch command {
	case "群词云", "今日词云":
		days, title = 1, "今日词云"
	case "个人词云", "我的词云":
		user, title = e.UserID, "我的词云"
	case "群聊周报", "本周群报":
		digest, title = true, "音无群聊周报"
	}
	now := p.now().In(shanghai)
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if cfg.cooldown > 0 {
		key := fmt.Sprintf("cooldown:%d:%d", s.account, s.group)
		ok, err := c.Store.SetNX(read, key, []byte("1"), time.Duration(cfg.cooldown)*time.Second)
		if err != nil {
			return pluginkit.ReplyText(ctx, c, busyText)
		}
		if !ok {
			return sdk.Next, nil
		}
	}
	// FIFO fence: a query immediately following a burst includes accepted
	// writes, without making ordinary messages wait for storage.
	done := make(chan struct{})
	if !p.enqueue(job{delta: delta{scope: s}, barrier: done}) {
		return pluginkit.ReplyText(ctx, c, busyText)
	}
	select {
	case <-done:
	case <-read.Done():
		return pluginkit.ReplyText(ctx, c, busyText)
	}
	data, err := s.report(read, c.Store, now, user, days, cfg.extra)
	if err != nil {
		return pluginkit.ReplyText(ctx, c, busyText)
	}
	if len(data.Words) < cfg.minimum {
		return pluginkit.ReplyText(ctx, c, fmt.Sprintf("%s还差 %d 个不同的词就能生成了，再聊一会儿吧。", title, cfg.minimum-len(data.Words)))
	}
	view := makeCard(data, title, now, days, digest, user != 0, cfg.limit, p.seed)
	return sendCard(ctx, c, view)
}
