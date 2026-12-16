package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	// ErrAccountNotFound reports an AccountID that is not present in the
	// configured/runtime account table.
	ErrAccountNotFound = errors.New("onebot account is not registered")
	// ErrAccountOffline reports a known account whose connection is not usable
	// (dialing, disconnected, or its current identity no longer matches).
	ErrAccountOffline = errors.New("onebot account is offline")
	// ErrAccountRequired reports an accountless send when several accounts are
	// configured and no default account was selected.
	ErrAccountRequired = errors.New("onebot account id is required")
	// ErrAccountConflict reports two connections claiming the same self_id.
	ErrAccountConflict = errors.New("onebot account identity conflict")
	// ErrAccountMismatch reports a configured self_id or connection identity
	// disagreeing with the requested account.
	ErrAccountMismatch = errors.New("onebot account identity mismatch")
)

type accountRoute struct {
	client *onebotv11.Client
	online bool
}

type accountStatus struct {
	AccountID int64
	Online    bool
}

// accountRouter owns the SelfID -> OneBot connection table. It implements both
// the legacy message.Sender and the SDK Querier, plus the optional account-
// aware extensions consumed by the plugin manager. All routing decisions are
// made under mu; protocol calls happen after the lock is released.
type accountRouter struct {
	logger *slog.Logger

	mu        sync.RWMutex
	clients   []*onebotv11.Client
	expected  map[*onebotv11.Client]int64
	routes    map[int64]*accountRoute
	defaultID int64
	// defaultClient is the sole legacy account or the explicitly selected
	// default connection. It permits accountless task sends before any event
	// has taught the router the runtime SelfID.
	defaultClient *onebotv11.Client
	// reverse accepts protocol-side initiated websockets. It is nil unless
	// onebot.reverse_ws.enabled is true.
	reverse *onebotv11.ReverseServer
	// archived accumulates the monotonic counters of clients that have been
	// removed from r.clients (for example reverse connections that ended).
	// Connected is never archived: it only reflects live clients in Stats().
	// Guarded by r.mu.
	archived onebotv11.Stats
}

var (
	_ message.AccountSender                  = (*accountRouter)(nil)
	_ message.AccountForwardSender           = (*accountRouter)(nil)
	_ message.AccountPokeSender              = (*accountRouter)(nil)
	_ sdk.Querier                            = (*accountRouter)(nil)
	_ sdk.GroupMemberLister                  = (*accountRouter)(nil)
	_ pluginmanager.AccountQuerier           = (*accountRouter)(nil)
	_ pluginmanager.AccountGroupMemberLister = (*accountRouter)(nil)
)

func newAccountRouter(logger *slog.Logger, defaultAccountID int64) *accountRouter {
	if logger == nil {
		logger = slog.Default()
	}
	return &accountRouter{
		logger:    logger,
		expected:  make(map[*onebotv11.Client]int64),
		routes:    make(map[int64]*accountRoute),
		defaultID: defaultAccountID,
	}
}

// addClient registers one configured connection. An explicit expected SelfID
// creates an offline route immediately, so an explicit send before the first
// event is reported as offline rather than "unknown". isDefault selects the
// accountless-send fallback.
func (r *accountRouter) addClient(client *onebotv11.Client, expectedSelfID int64, isDefault bool) error {
	if client == nil {
		return fmt.Errorf("onebot account client is nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if route, exists := r.routes[expectedSelfID]; expectedSelfID > 0 && exists && route.client != client {
		return fmt.Errorf("%w: self_id %d", ErrAccountConflict, expectedSelfID)
	}
	r.clients = append(r.clients, client)
	r.expected[client] = expectedSelfID
	if expectedSelfID > 0 {
		r.routes[expectedSelfID] = &accountRoute{client: client}
		if r.defaultID == expectedSelfID {
			isDefault = true
		}
	}
	if isDefault {
		r.defaultClient = client
		if r.defaultID == 0 && expectedSelfID > 0 {
			r.defaultID = expectedSelfID
		}
	}
	return nil
}

// addReverseClient registers one accepted reverse connection at runtime. A
// reconnect for the same self_id replaces an offline predecessor; an online
// predecessor still owns the route and the new socket is rejected as a conflict.
func (r *accountRouter) addReverseClient(client *onebotv11.Client, expectedSelfID int64, isDefault bool) error {
	if client == nil {
		return fmt.Errorf("onebot account client is nil")
	}
	if expectedSelfID <= 0 {
		return fmt.Errorf("%w: reverse connection requires a positive self_id", ErrAccountMismatch)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if route, exists := r.routes[expectedSelfID]; exists && route.client != client {
		if route.online || route.client.Stats().Connected {
			return fmt.Errorf("%w: self_id %d is already online", ErrAccountConflict, expectedSelfID)
		}
		r.removeClientLocked(route.client)
	}
	r.clients = append(r.clients, client)
	r.expected[client] = expectedSelfID
	r.routes[expectedSelfID] = &accountRoute{client: client, online: true}
	if isDefault {
		r.defaultClient = client
		if r.defaultID == 0 {
			r.defaultID = expectedSelfID
		}
	}
	return nil
}

// removeClient drops a reverse connection that has ended. Its route remains
// known-but-offline so an explicit send gets ErrAccountOffline until the same
// account reconnects. Configured forward clients are never removed this way.
func (r *accountRouter) removeClient(client *onebotv11.Client) {
	if client == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeClientLocked(client)
}

func (r *accountRouter) removeClientLocked(client *onebotv11.Client) {
	removed := false
	for i, candidate := range r.clients {
		if candidate == client {
			r.clients = append(r.clients[:i], r.clients[i+1:]...)
			removed = true
			break
		}
	}
	if removed {
		// Archive the monotonic counters exactly once, only when the client was
		// actually present in the active list. Duplicate cleanup calls (for
		// example addReverseClient replacing an offline predecessor followed by
		// the old handler's deferred removeClient) must not double-count.
		stats := client.Stats()
		r.archived.ConnectTotal += stats.ConnectTotal
		r.archived.DisconnectTotal += stats.DisconnectTotal
		r.archived.MalformedEventsTotal += stats.MalformedEventsTotal
	}
	delete(r.expected, client)
	for _, route := range r.routes {
		if route.client == client {
			route.online = false
		}
	}
	if r.defaultClient == client {
		r.defaultClient = nil
	}
}

func (r *accountRouter) bind(client *onebotv11.Client, accountID int64) error {
	if client == nil {
		return fmt.Errorf("onebot account client is nil")
	}
	if accountID <= 0 {
		return fmt.Errorf("%w: positive self_id is required", ErrAccountMismatch)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	expected := r.expected[client]
	if expected > 0 && expected != accountID {
		return fmt.Errorf("%w: connection expects %d, event carries %d", ErrAccountMismatch, expected, accountID)
	}
	if existing := r.routes[accountID]; existing != nil && existing.client != client {
		if existing.online || existing.client.Stats().Connected {
			return fmt.Errorf("%w: self_id %d is already routed to another connection", ErrAccountConflict, accountID)
		}
	}
	// A pinned connection represents exactly one account. A legacy unpinned
	// connection may multiplex several bot accounts, matching the long-standing
	// single-endpoint deployment behavior.
	if expected > 0 {
		for id, route := range r.routes {
			if route.client == client && id != accountID && route.online {
				return fmt.Errorf("%w: this connection already represents account %d", ErrAccountMismatch, id)
			}
		}
	}
	r.routes[accountID] = &accountRoute{client: client, online: true}
	return nil
}

// markOnline marks configured routes for a live client usable again. It is
// reported by the adapter outside its own lock as soon as the websocket
// attaches, so a default-account task send does not have to wait for the first
// inbound event.
func (r *accountRouter) markOnline(client *onebotv11.Client) {
	if client == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, route := range r.routes {
		if route.client == client {
			route.online = true
		}
	}
}

// markOffline is invoked when a websocket leaves. The route is retained as a
// known-but-offline account so explicit routing gets ErrAccountOffline rather
// than silently selecting another connection. A reconnect rebinds on the
// first event.
func (r *accountRouter) markOffline(client *onebotv11.Client) {
	if client == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, route := range r.routes {
		if route.client == client {
			route.online = false
		}
	}
}

func (r *accountRouter) setReverse(server *onebotv11.ReverseServer) {
	r.mu.Lock()
	r.reverse = server
	r.mu.Unlock()
}

func (r *accountRouter) hasDefault() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defaultClient != nil || r.defaultID > 0
}

func (r *accountRouter) route(accountID int64) (*onebotv11.Client, error) {
	if accountID == 0 {
		return r.defaultRoute()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	route, ok := r.routes[accountID]
	if !ok {
		return nil, fmt.Errorf("%w: account %d", ErrAccountNotFound, accountID)
	}
	if !route.online || !route.client.Stats().Connected {
		return nil, fmt.Errorf("%w: account %d", ErrAccountOffline, accountID)
	}
	expected := r.expected[route.client]
	if expected > 0 {
		if current := route.client.SelfID(); current != 0 && current != accountID {
			return nil, fmt.Errorf("%w: account %d is now represented by %d", ErrAccountMismatch, accountID, current)
		}
		if expected != accountID {
			return nil, fmt.Errorf("%w: account %d is not the configured self_id", ErrAccountMismatch, accountID)
		}
	}
	return route.client, nil
}

func (r *accountRouter) defaultRoute() (*onebotv11.Client, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.defaultID > 0 {
		if route, ok := r.routes[r.defaultID]; ok {
			if !route.online || !route.client.Stats().Connected {
				return nil, fmt.Errorf("%w: default account %d", ErrAccountOffline, r.defaultID)
			}
			return route.client, nil
		}
	}
	client := r.defaultClient
	if client == nil {
		// A single configured connection is unambiguous even when the caller did
		// not fill default_account explicitly.
		if len(r.clients) == 1 {
			client = r.clients[0]
		} else {
			return nil, ErrAccountRequired
		}
	}
	if !client.Stats().Connected {
		return nil, fmt.Errorf("%w: default account", ErrAccountOffline)
	}
	current := client.SelfID()
	if r.defaultID > 0 && current != 0 && current != r.defaultID {
		return nil, fmt.Errorf("%w: default account %d, connected as %d", ErrAccountMismatch, r.defaultID, current)
	}
	if expected := r.expected[client]; r.defaultID > 0 && expected > 0 && expected != r.defaultID {
		return nil, fmt.Errorf("%w: default account %d is not the configured self_id", ErrAccountMismatch, r.defaultID)
	}
	return client, nil
}

// SendMessage routes the legacy Sender form. AccountID from the SDK is carried
// in message.Outgoing; zero uses the router's default.
func (r *accountRouter) SendMessage(ctx context.Context, outgoing message.Outgoing) (message.Result, error) {
	return r.SendMessageForAccount(ctx, outgoing.AccountID, outgoing)
}

func (r *accountRouter) SendMessageForAccount(ctx context.Context, accountID int64, outgoing message.Outgoing) (message.Result, error) {
	client, err := r.route(accountID)
	if err != nil {
		return message.Result{}, err
	}
	return client.SendMessage(ctx, outgoing)
}

func (r *accountRouter) DeleteMessage(ctx context.Context, messageID int64) error {
	return r.DeleteMessageForAccount(ctx, 0, messageID)
}

func (r *accountRouter) DeleteMessageForAccount(ctx context.Context, accountID int64, messageID int64) error {
	client, err := r.route(accountID)
	if err != nil {
		return err
	}
	return client.DeleteMessage(ctx, messageID)
}

func (r *accountRouter) SendForwardMessage(ctx context.Context, outgoing message.Outgoing) (message.Result, error) {
	return r.SendForwardMessageForAccount(ctx, outgoing.AccountID, outgoing)
}

func (r *accountRouter) SendForwardMessageForAccount(ctx context.Context, accountID int64, outgoing message.Outgoing) (message.Result, error) {
	client, err := r.route(accountID)
	if err != nil {
		return message.Result{}, err
	}
	return client.SendForwardMessage(ctx, outgoing)
}

func (r *accountRouter) SendPoke(ctx context.Context, poke message.Poke) error {
	return r.SendPokeForAccount(ctx, 0, poke)
}

func (r *accountRouter) SendPokeForAccount(ctx context.Context, accountID int64, poke message.Poke) error {
	client, err := r.route(accountID)
	if err != nil {
		return err
	}
	return client.SendPoke(ctx, poke)
}

func (r *accountRouter) GetLoginInfo(ctx context.Context) (sdk.LoginInfo, error) {
	return r.GetLoginInfoForAccount(ctx, 0)
}

func (r *accountRouter) GetLoginInfoForAccount(ctx context.Context, accountID int64) (sdk.LoginInfo, error) {
	client, err := r.route(accountID)
	if err != nil {
		return sdk.LoginInfo{}, err
	}
	return client.GetLoginInfo(ctx)
}

func (r *accountRouter) GetMessage(ctx context.Context, messageID int64) (sdk.MessageRecord, error) {
	return r.GetMessageForAccount(ctx, 0, messageID)
}

func (r *accountRouter) GetMessageForAccount(ctx context.Context, accountID int64, messageID int64) (sdk.MessageRecord, error) {
	client, err := r.route(accountID)
	if err != nil {
		return sdk.MessageRecord{}, err
	}
	return client.GetMessage(ctx, messageID)
}

func (r *accountRouter) GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	return r.GetGroupMemberInfoForAccount(ctx, 0, groupID, userID)
}

func (r *accountRouter) GetGroupMemberInfoForAccount(ctx context.Context, accountID int64, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	client, err := r.route(accountID)
	if err != nil {
		return sdk.GroupMemberInfo{}, err
	}
	return client.GetGroupMemberInfo(ctx, groupID, userID)
}

func (r *accountRouter) GetGroupMemberList(ctx context.Context, groupID int64) ([]sdk.GroupMemberInfo, error) {
	return r.GetGroupMemberListForAccount(ctx, 0, groupID)
}

func (r *accountRouter) GetGroupInfo(ctx context.Context, groupID int64) (sdk.GroupInfo, error) {
	return r.GetGroupInfoForAccount(ctx, 0, groupID)
}

func (r *accountRouter) GetGroupInfoForAccount(ctx context.Context, accountID int64, groupID int64) (sdk.GroupInfo, error) {
	client, err := r.route(accountID)
	if err != nil {
		return sdk.GroupInfo{}, err
	}
	return client.GetGroupInfo(ctx, groupID)
}

func (r *accountRouter) GetGroupMemberListForAccount(ctx context.Context, accountID int64, groupID int64) ([]sdk.GroupMemberInfo, error) {
	client, err := r.route(accountID)
	if err != nil {
		return nil, err
	}
	return client.GetGroupMemberList(ctx, groupID)
}

// AccountStatuses returns one row per configured/runtime account. Pinned
// connections use their configured self_id; a legacy unpinned connection uses
// every route learned from events, or a single zero-id row until an identity is
// known. Rows are sorted by account id for a stable status panel.
func (r *accountRouter) AccountStatuses() []accountStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]accountStatus, 0, len(r.clients))
	for _, client := range r.clients {
		expected := r.expected[client]
		if expected > 0 {
			online := client.Stats().Connected
			if route := r.routes[expected]; route != nil {
				online = online && route.online
			}
			result = append(result, accountStatus{AccountID: expected, Online: online})
			continue
		}
		learned := false
		for accountID, route := range r.routes {
			if route.client != client {
				continue
			}
			learned = true
			result = append(result, accountStatus{
				AccountID: accountID,
				Online:    route.online && client.Stats().Connected,
			})
		}
		if !learned {
			result = append(result, accountStatus{
				AccountID: client.SelfID(),
				Online:    client.Stats().Connected,
			})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].AccountID < result[j].AccountID
	})
	return result
}

// Stats aggregates the read-only connection counters across every configured
// client. Connected is true when at least one account is live.
func (r *accountRouter) Stats() onebotv11.Stats {
	r.mu.RLock()
	clients := append([]*onebotv11.Client(nil), r.clients...)
	archived := r.archived
	r.mu.RUnlock()
	// Start from the counters of clients that were already removed (with
	// Connected=false) so disconnect/reconnect cycles stay monotonic and never
	// dip while a client moves from the active list to the archive.
	aggregate := onebotv11.Stats{
		ConnectTotal:         archived.ConnectTotal,
		DisconnectTotal:      archived.DisconnectTotal,
		MalformedEventsTotal: archived.MalformedEventsTotal,
	}
	for _, client := range clients {
		stats := client.Stats()
		aggregate.Connected = aggregate.Connected || stats.Connected
		aggregate.ConnectTotal += stats.ConnectTotal
		aggregate.DisconnectTotal += stats.DisconnectTotal
		aggregate.MalformedEventsTotal += stats.MalformedEventsTotal
	}
	return aggregate
}

// Run starts every configured client concurrently and waits for all of them to
// observe the same context cancellation. This is the protocol-intake stage of
// App.Run: no dispatcher drain or plugin stop begins until every connection has
// stopped receiving events.
//
// Forward Client.Run reconnects forever until its context ends; ReverseServer.Run
// returns immediately on a fatal listen/serve error. All runners share a child
// context: the first runner that returns while the caller's context is still
// live (an error, a recovered panic, or an unexpected early nil) cancels the
// siblings and is reported, so a dead reverse listener or a panicked client
// cannot stay hidden behind still-reconnecting forward clients.
func (r *accountRouter) Run(ctx context.Context) error {
	r.mu.RLock()
	clients := append([]*onebotv11.Client(nil), r.clients...)
	reverse := r.reverse
	r.mu.RUnlock()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	runs := len(clients)
	if reverse != nil {
		runs++
	}
	errCh := make(chan error, runs)
	watch := func(name string, run func(context.Context) error) {
		defer wg.Done()
		err := safeRun(func() error { return run(runCtx) }, r.logger)
		if runCtx.Err() != nil {
			// Normal stop: the caller cancelled, or a sibling already reported
			// the fault that ended the shared context.
			return
		}
		if err != nil {
			errCh <- fmt.Errorf("%s: %w", name, err)
		} else {
			errCh <- fmt.Errorf("%s exited unexpectedly", name)
		}
		cancel()
	}
	for _, client := range clients {
		client := client
		wg.Add(1)
		go watch("onebot client", func(ctx context.Context) error { return client.Run(ctx) })
	}
	if reverse != nil {
		wg.Add(1)
		go watch("reverse websocket", func(ctx context.Context) error { return reverse.Run(ctx) })
	}
	wg.Wait()
	close(errCh)
	var result error
	for err := range errCh {
		result = errors.Join(result, err)
	}
	return result
}

func (r *accountRouter) firstClient() *onebotv11.Client {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.defaultClient != nil {
		return r.defaultClient
	}
	if len(r.clients) == 0 {
		return nil
	}
	return r.clients[0]
}

// accountEventHandler binds the source connection to the event's self_id
// before the dispatcher sees it. A self_id conflict is logged and dropped: a
// reply must never be routed through a connection that claims another bot
// account.
type accountEventHandler struct {
	router *accountRouter
	client *onebotv11.Client
	next   func(context.Context, *event.Event) error
}

func (h *accountEventHandler) Dispatch(ctx context.Context, evt *event.Event) {
	if h == nil || h.next == nil || evt == nil {
		return
	}
	if evt.SelfID > 0 {
		if err := h.router.bind(h.client, evt.SelfID); err != nil {
			h.router.logger.Warn("ignore OneBot event with unroutable account",
				"self_id", evt.SelfID, "error", err)
			return
		}
	}
	_ = h.next(ctx, evt)
}
