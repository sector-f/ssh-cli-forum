package service

// A deterministic test kit for the script runtime.
//
// It replaces the three things that make runtime tests slow and fuzzy:
//
//   - the clock: a clock.Fake that moves only when a test says so;
//   - the script engine: fakeEngine, whose cost, errors and output are scripted
//     per test (no Lua, no calibrated busy loops);
//   - the database: fakeStore, an in-memory WorldStore that implements exactly
//     the methods the runtime reaches (any other method panics through the
//     embedded nil interface, so a test that strays into new territory fails
//     loudly instead of silently reading zero values).
//
// The runtime runs WITHOUT a goroutine. Nobody calls Start, so there is no
// run loop: the test goroutine is the loop. Hub events (Join, Say, leaving) and
// requests (Examine, Reload) only enqueue closures on rt.inbox, exactly as in
// production, and k.pump() runs them, in order, until the inbox is empty.
// Methods that wait for the loop (UseItem, ItemVerbs, CheckSource) are run by
// k.await, which executes the request on a helper goroutine and pumps the inbox
// on the test goroutine until it answers, so every closure still runs on the
// test goroutine, one at a time. Time-driven work goes through k.advance, which
// steps the fake clock and feeds the runtime's tick exactly as run() would.
// Everything is single-threaded and instant.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/clock"
	"github.com/sector-f/ssh-cli-forum/internal/script"
)

// --- in-memory store -----------------------------------------------------------

type stateKey struct {
	kind string
	id   int
	key  string
}

type fakeStore struct {
	WorldStore // nil: methods the runtime should not reach panic

	// mu makes the store's methods safe to call from several goroutines (the run
	// loop and members' goroutines). The test helpers (addItem, item, ...) do not
	// lock: tests use them only while nothing else is running.
	mu sync.Mutex

	rooms map[int]WorldRoom
	items map[int][]WorldItem // by room, in creation order
	state map[stateKey]string

	ignores map[[2]int]bool // {user, item}

	// disableErr, if set, is returned by the Disable* methods.
	disableErr error
	// disables records every Disable* call that reached the store, as
	// "item 3" / "room 1", whether or not it matched.
	disables []string
	// clock stamps saves; nil means the zero time.
	clock *clock.Fake
	// The control record, and how many times it was read.
	scriptingOff bool
	epoch        int64
	controlReads int
	controlErr   error // when set, GetWorldScriptControl fails with it

	bans       map[int]string // userID -> reason
	banners    []string
	notices    []fakeNotice
	nextNotice int
	// failures injects store errors, see failNth.
	failures map[string]*injectedFailure
	// declared says which verbs a source declares (what saving it would store); the
	// kit sets it from its registered fake scripts.
	declared func(source string) []string
}

// injectedFailure makes one call of a store method fail.
type injectedFailure struct {
	left int // calls still to let through before the failing one
	err  error
}

// failNth makes the nth next call (1 = the very next) of the store method op fail
// once with err. Only the methods that call injected consult it.
func (s *fakeStore) failNth(op string, nth int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures == nil {
		s.failures = map[string]*injectedFailure{}
	}
	s.failures[op] = &injectedFailure{left: nth - 1, err: err}
}

// injected returns the error op should fail with now, if any. The caller holds s.mu.
func (s *fakeStore) injected(op string) error {
	f := s.failures[op]
	if f == nil {
		return nil
	}
	if f.left > 0 {
		f.left--
		return nil
	}
	delete(s.failures, op)
	return f.err
}

func newFakeStore() *fakeStore {
	return &fakeStore{rooms: map[int]WorldRoom{}, items: map[int][]WorldItem{}, state: map[stateKey]string{}, ignores: map[[2]int]bool{}}
}

func (s *fakeStore) addRoom(id int, name string, ownerID int) {
	s.rooms[id] = WorldRoom{ID: id, Slug: Slugify(name), Name: name, OwnerID: ownerID, ScriptPolicy: ScriptPolicyOpen}
}

func (s *fakeStore) setRoomScript(id int, source string, enabled bool) {
	r := s.rooms[id]
	r.Script, r.ScriptEnabled = source, enabled
	s.rooms[id] = r
}

// addItem places an item created by creatorID. A non-empty source is enabled and,
// as when a member saves one, is the creator's: the store records its author and
// the verbs it declares.
func (s *fakeStore) addItem(roomID, id int, name string, creatorID int, source string) {
	it := WorldItem{
		ID: id, RoomID: roomID, Slug: Slugify(name), Name: name, Description: "A thing.",
		CreatorID: creatorID, Script: source, ScriptEnabled: source != "",
	}
	if source != "" {
		it.ScriptAuthorID = creatorID
		if s.declared != nil {
			it.Verbs = s.declared(source)
		}
	}
	s.items[roomID] = append(s.items[roomID], it)
}

func (s *fakeStore) now() time.Time {
	if s.clock == nil {
		return time.Time{}
	}
	return s.clock.Now()
}

func (s *fakeStore) item(id int) *WorldItem {
	for _, list := range s.items {
		for i := range list {
			if list[i].ID == id {
				return &list[i]
			}
		}
	}
	return nil
}

// setItemSource is the author saving a new version (without telling the runtime).
func (s *fakeStore) setItemSource(id int, source string, enabled bool) {
	it := s.item(id)
	it.Script, it.ScriptEnabled = source, enabled
	if s.declared != nil {
		it.Verbs = s.declared(source)
	}
}

func (s *fakeStore) deleteItem(id int) {
	for room, list := range s.items {
		for i := range list {
			if list[i].ID == id {
				s.items[room] = append(append([]WorldItem(nil), list[:i]...), list[i+1:]...)
				return
			}
		}
	}
}

func (s *fakeStore) GetWorldRoomByID(_ context.Context, id int) (WorldRoom, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rooms[id]
	if !ok {
		return WorldRoom{}, ErrRoomNotFound
	}
	return r, nil
}

func (s *fakeStore) SetWorldRoomScriptPolicy(_ context.Context, id int, policy string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rooms[id]
	if !ok {
		return ErrRoomNotFound
	}
	r.ScriptPolicy = policy
	s.rooms[id] = r
	return nil
}

func (s *fakeStore) GetWorldItemBySlug(_ context.Context, roomID int, slug string) (WorldItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items[roomID] {
		if it.Slug == slug {
			return it, nil
		}
	}
	return WorldItem{}, ErrItemNotFound
}

func (s *fakeStore) ListWorldItems(_ context.Context, roomID int) ([]WorldItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]WorldItem(nil), s.items[roomID]...), nil
}

func (s *fakeStore) GetWorldObjectState(_ context.Context, kind string, id int, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.state[stateKey{kind, id, key}]
	return v, ok, nil
}

func (s *fakeStore) SetWorldObjectState(_ context.Context, kind string, id int, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state[stateKey{kind, id, key}] = value
	return nil
}

func (s *fakeStore) CountWorldObjectState(_ context.Context, kind string, id int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k := range s.state {
		if k.kind == kind && k.id == id {
			n++
		}
	}
	return n, nil
}

// DisableWorldItemScript has the real store's semantics: the flag is cleared
// only if the stored source is still the one that failed; a missing object or a
// newer source is not an error (changed is false).
func (s *fakeStore) DisableWorldItemScript(_ context.Context, itemID int, source, reason string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disables = append(s.disables, fmt.Sprintf("item %d", itemID))
	if s.disableErr != nil {
		return false, s.disableErr
	}
	if it := s.item(itemID); it != nil && it.Script == source {
		it.ScriptEnabled = false
		it.ScriptDisabledReason = reason
		return true, nil
	}
	return false, nil
}

func (s *fakeStore) DisableWorldRoomScript(_ context.Context, roomID int, source, reason string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disables = append(s.disables, fmt.Sprintf("room %d", roomID))
	if s.disableErr != nil {
		return false, s.disableErr
	}
	if r, ok := s.rooms[roomID]; ok && r.Script == source {
		r.ScriptEnabled = false
		r.ScriptDisabledReason = reason
		s.rooms[roomID] = r
		return true, nil
	}
	return false, nil
}

// GetWorldScriptControl serves the control record a test sets with setControl;
// every call is counted.
func (s *fakeStore) GetWorldScriptControl(context.Context) (bool, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.controlReads++
	if s.controlErr != nil {
		return false, 0, s.controlErr
	}
	return !s.scriptingOff, s.epoch, nil
}

// setControlError makes every control read fail with err until it is called with nil.
func (s *fakeStore) setControlError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.controlErr = err
}

// setControl is an administrator (or forumctl) changing the control record.
func (s *fakeStore) setControl(enabled bool, epoch int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scriptingOff, s.epoch = !enabled, epoch
}

// GetWorldScriptBan serves the suspensions a test sets with ban.
func (s *fakeStore) GetWorldScriptBan(_ context.Context, userID int) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reason, banned := s.bans[userID]
	return reason, banned, nil
}

// ban suspends userID's scripting.
func (s *fakeStore) ban(userID int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bans == nil {
		s.bans = map[int]string{}
	}
	s.bans[userID] = reason
}

// --- the script administration part of the fake store ---------------------------

func kitName(id int) string {
	for name, uid := range kitUsers {
		if uid == id {
			return name
		}
	}
	return ""
}

func (s *fakeStore) GetUserByUsername(_ context.Context, username string) (User, error) {
	id, ok := kitUsers[strings.ToLower(username)]
	if !ok {
		return User{}, ErrUserNotFound
	}
	role := RoleMember
	if id == kitDave {
		role = RoleAdmin
	}
	return User{ID: id, Username: kitName(id), Role: role, Status: StatusActive}, nil
}

func (s *fakeStore) GetWorldRoomBySlug(_ context.Context, slug string) (WorldRoom, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rooms {
		if r.Slug == slug {
			return r, nil
		}
	}
	return WorldRoom{}, ErrRoomNotFound
}

func (s *fakeStore) ListWorldRooms(context.Context) ([]WorldRoom, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rooms []WorldRoom
	for _, r := range s.rooms {
		rooms = append(rooms, r)
	}
	return rooms, nil
}

func (s *fakeStore) scriptedObjects() []ScriptedObject {
	var out []ScriptedObject
	for id, r := range s.rooms {
		if r.Script != "" {
			out = append(out, ScriptedObject{Kind: WorldOwnerRoom, ID: id, Path: r.Slug, Name: r.Name, RoomName: r.Name,
				Owner: kitName(r.OwnerID), OwnerID: r.OwnerID, Author: kitName(r.ScriptAuthorID), AuthorID: r.ScriptAuthorID,
				Enabled: r.ScriptEnabled, SourceBytes: len(r.Script), UpdatedAt: r.ScriptUpdatedAt, DisabledReason: r.ScriptDisabledReason, Policy: r.ScriptPolicy})
		}
		for _, it := range s.items[id] {
			if it.Script != "" {
				out = append(out, ScriptedObject{Kind: WorldOwnerItem, ID: it.ID, Path: r.Slug + "/" + it.Slug, Name: it.Name, RoomName: r.Name,
					Owner: kitName(it.CreatorID), OwnerID: it.CreatorID, Author: kitName(it.ScriptAuthorID), AuthorID: it.ScriptAuthorID,
					Enabled: it.ScriptEnabled, SourceBytes: len(it.Script), UpdatedAt: it.ScriptUpdatedAt, DisabledReason: it.ScriptDisabledReason, Policy: r.ScriptPolicy})
			}
		}
	}
	return out
}

func (s *fakeStore) ListWorldScriptedObjects(context.Context) ([]ScriptedObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scriptedObjects(), nil
}

func (s *fakeStore) ListEnabledWorldScriptsByAuthor(_ context.Context, userID int) ([]ScriptedObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("ListEnabledWorldScriptsByAuthor"); err != nil {
		return nil, err
	}
	var out []ScriptedObject
	for _, o := range s.scriptedObjects() {
		if o.AuthorID == userID && o.Enabled {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (s *fakeStore) ForceDisableWorldItemScript(_ context.Context, itemID int, reason string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("ForceDisableWorldItemScript"); err != nil {
		return false, err
	}
	if it := s.item(itemID); it != nil && it.ScriptEnabled {
		it.ScriptEnabled, it.ScriptDisabledReason = false, reason
		return true, nil
	}
	return false, nil
}

func (s *fakeStore) ForceDisableWorldRoomScript(_ context.Context, roomID int, reason string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("ForceDisableWorldRoomScript"); err != nil {
		return false, err
	}
	if r, ok := s.rooms[roomID]; ok && r.ScriptEnabled {
		r.ScriptEnabled, r.ScriptDisabledReason = false, reason
		s.rooms[roomID] = r
		return true, nil
	}
	return false, nil
}

func (s *fakeStore) AddWorldScriptBan(_ context.Context, userID, bannedBy int, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("AddWorldScriptBan"); err != nil {
		return err
	}
	if s.bans == nil {
		s.bans = map[int]string{}
	}
	s.bans[userID], s.banners = reason, append(s.banners, kitName(bannedBy))
	return nil
}

func (s *fakeStore) RemoveWorldScriptBan(_ context.Context, userID int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("RemoveWorldScriptBan"); err != nil {
		return false, err
	}
	_, was := s.bans[userID]
	delete(s.bans, userID)
	return was, nil
}

func (s *fakeStore) ListWorldScriptBans(context.Context) ([]ScriptBan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ScriptBan
	for id, reason := range s.bans {
		out = append(out, ScriptBan{UserID: id, Username: kitName(id), BannedBy: "dave", Reason: reason})
	}
	return out, nil
}

func (s *fakeStore) BumpWorldScriptEpoch(context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("BumpWorldScriptEpoch"); err != nil {
		return 0, err
	}
	s.epoch++
	return s.epoch, nil
}

func (s *fakeStore) SetWorldScriptingEnabled(_ context.Context, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("SetWorldScriptingEnabled"); err != nil {
		return err
	}
	s.scriptingOff = !enabled
	return nil
}

type fakeNotice struct {
	ScriptNotice
	userID int
	read   bool
}

func (s *fakeStore) AddWorldScriptNotice(_ context.Context, userID int, text string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.injected("AddWorldScriptNotice"); err != nil {
		return 0, err
	}
	s.nextNotice++
	s.notices = append(s.notices, fakeNotice{ScriptNotice: ScriptNotice{ID: s.nextNotice, Text: text}, userID: userID})
	return s.nextNotice, nil
}

func (s *fakeStore) MarkWorldScriptNoticeRead(_ context.Context, id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.notices {
		if s.notices[i].ID == id {
			s.notices[i].read = true
		}
	}
	return nil
}

func (s *fakeStore) TakeWorldScriptNotices(_ context.Context, userID int) ([]ScriptNotice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ScriptNotice
	for i := range s.notices {
		if s.notices[i].userID == userID && !s.notices[i].read {
			s.notices[i].read = true
			out = append(out, s.notices[i].ScriptNotice)
		}
	}
	return out, nil
}

// noticesFor lists every notice (read or not) stored for userID, as text.
func (s *fakeStore) noticesFor(userID int) (all []string, unread []string) {
	for _, n := range s.notices {
		if n.userID == userID {
			all = append(all, n.Text)
			if !n.read {
				unread = append(unread, n.Text)
			}
		}
	}
	return all, unread
}

func (s *fakeStore) SetWorldItemScript(_ context.Context, roomID int, slug string, w ScriptWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items[roomID] {
		it := &s.items[roomID][i]
		if it.Slug != slug {
			continue
		}
		it.Script, it.ScriptEnabled = w.Source, w.Enabled
		it.Verbs = append([]string{}, w.Verbs...)
		if w.Enabled {
			it.ScriptAuthorID, it.ScriptUpdatedAt, it.ScriptDisabledReason = w.AuthorID, s.now(), ""
		} else {
			it.ScriptDisabledReason = w.Reason
		}
		return nil
	}
	return ErrItemNotFound
}

func (s *fakeStore) SetWorldRoomScript(_ context.Context, roomID int, w ScriptWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rooms[roomID]
	if !ok {
		return ErrRoomNotFound
	}
	r.Script, r.ScriptEnabled = w.Source, w.Enabled
	if w.Enabled {
		r.ScriptAuthorID, r.ScriptUpdatedAt, r.ScriptDisabledReason = w.AuthorID, s.now(), ""
	} else {
		r.ScriptDisabledReason = w.Reason
	}
	s.rooms[roomID] = r
	return nil
}

// CountRunnableWorldItemScripts uses ScriptMayRun directly; the real store's SQL
// is checked against it in internal/storage/sqlite.
func (s *fakeStore) CountRunnableWorldItemScripts(_ context.Context, roomID, exclude int, policy string, ownerID int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, it := range s.items[roomID] {
		if it.ID != exclude && it.ScriptEnabled && it.Script != "" && ScriptMayRun(policy, ownerID, it.ScriptAuthorID) {
			n++
		}
	}
	return n, nil
}

func (s *fakeStore) CountEnabledWorldItemScriptsByCreator(_ context.Context, creator, exclude int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, list := range s.items {
		for _, it := range list {
			if it.CreatorID == creator && it.ID != exclude && it.ScriptEnabled && it.Script != "" {
				n++
			}
		}
	}
	return n, nil
}

func (s *fakeStore) AddWorldItemIgnore(_ context.Context, userID, itemID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ignores[[2]int{userID, itemID}] = true
	return nil
}

func (s *fakeStore) RemoveWorldItemIgnore(_ context.Context, userID, itemID int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := [2]int{userID, itemID}
	had := s.ignores[key]
	delete(s.ignores, key)
	return had, nil
}

func (s *fakeStore) ListIgnoredWorldItems(_ context.Context, userID, roomID int) ([]WorldItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []WorldItem
	for _, it := range s.items[roomID] {
		if s.ignores[[2]int{userID, it.ID}] {
			out = append(out, it)
		}
	}
	return out, nil
}

func (s *fakeStore) ListWorldItemIgnores(_ context.Context, userID int) ([]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int
	for key := range s.ignores {
		if key[0] == userID {
			ids = append(ids, key[1])
		}
	}
	return ids, nil
}

// fakeUsers resolves actors for tests that go through a WorldSession.
type fakeUsers struct {
	UserService
	users map[int]User
}

func (u fakeUsers) GetUserByID(_ context.Context, id int) (User, error) {
	user, ok := u.users[id]
	if !ok {
		return User{}, errors.New("no such user")
	}
	return user, nil
}

// --- fake script engine ---------------------------------------------------------

// fakeScript is the behaviour shared by every engine built from one source. It
// is a pointer so a test can change it between events.
type fakeScript struct {
	verbs []string
	tick  int // TickSeconds

	loadErr  error         // New fails with this
	loadCost time.Duration // clock time the load takes

	cost time.Duration // clock time every Dispatch takes
	// run is the handler body. It may emit output through out and returns the
	// handler's error. A nil run is a handler that does nothing.
	run func(ev script.Event, out script.Emitter) error
}

type fakeEngine struct {
	src    string
	spec   *fakeScript
	kit    *kit
	out    script.Emitter
	store  script.Store   // what the runtime gave the script for self:get/self:set
	events []script.Event // every event dispatched, in order
	closes int
}

func (e *fakeEngine) Dispatch(ev script.Event) error {
	if e.closes > 0 {
		return errors.New("script is closed") // the real engine's answer
	}
	e.events = append(e.events, ev)
	var err error
	if e.spec.run != nil {
		err = e.spec.run(ev, e.out)
	}
	e.kit.clock.Elapse(e.spec.cost)
	return err
}

func (e *fakeEngine) Verbs() []string  { return e.spec.verbs }
func (e *fakeEngine) TickSeconds() int { return e.spec.tick }
func (e *fakeEngine) Close()           { e.closes++ }

// slow is a behaviour whose handlers take cost of fake time, but only for the
// listed event kinds (so that, say, the enter event of a join is free).
func (k *kit) slow(cost time.Duration, kinds ...string) *fakeScript {
	return &fakeScript{run: func(ev script.Event, _ script.Emitter) error {
		for _, kind := range kinds {
			if ev.Kind == kind {
				k.clock.Elapse(cost)
			}
		}
		return nil
	}}
}

// count is how many events of kind the engine has been dispatched.
func (e *fakeEngine) count(kind string) int {
	n := 0
	for _, ev := range e.events {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

func (e *fakeEngine) kinds() []string {
	var kinds []string
	for _, ev := range e.events {
		kinds = append(kinds, ev.Kind)
	}
	return kinds
}

// --- the kit --------------------------------------------------------------------

const (
	kitAlice = 1
	kitBob   = 2
	kitCarol = 3
	kitDave  = 4 // an administrator
)

var kitUsers = map[string]int{"alice": kitAlice, "bob": kitBob, "carol": kitCarol, "dave": kitDave}

type kit struct {
	t      *testing.T
	clock  *clock.Fake
	store  *fakeStore
	hub    *WorldHub
	rt     *WorldScriptRuntime
	ticker clock.Ticker // the runtime's tick source, fed by advance

	scripts  map[string]*fakeScript
	engMu    sync.Mutex    // the factory is called from members' goroutines (compile checks) too
	engines  []*fakeEngine // every engine ever built, in order
	nextSrc  int
	nextSess uint64
}

// newKit builds a runtime (not started) on a fake clock, fake store and fake
// engine. tweak adjusts the config before defaults are applied.
func newKit(t *testing.T, tweak ...func(*WorldScriptConfig)) *kit {
	t.Helper()
	k := &kit{
		t:       t,
		clock:   clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)),
		store:   newFakeStore(),
		hub:     NewWorldHub(),
		scripts: map[string]*fakeScript{},
	}
	k.store.clock = k.clock
	k.store.declared = func(src string) []string {
		k.engMu.Lock()
		defer k.engMu.Unlock()
		if spec := k.scripts[src]; spec != nil {
			return append([]string(nil), spec.verbs...)
		}
		return nil
	}
	cfg := WorldScriptConfig{Clock: k.clock}
	for _, f := range tweak {
		f(&cfg)
	}
	k.rt = NewWorldScriptRuntime(k.store, k.hub, cfg)
	k.rt.newScript = k.factory
	// The ticker run() would create in Start. advance feeds it.
	k.ticker = k.clock.NewTicker(k.rt.cfg.TickCheck)
	t.Cleanup(func() { k.ticker.Stop(); k.rt.Stop() })
	return k
}

// script registers a behaviour and returns the source string that selects it.
func (k *kit) script(spec *fakeScript) string {
	k.engMu.Lock()
	defer k.engMu.Unlock()
	k.nextSrc++
	src := fmt.Sprintf("fake-script-%d", k.nextSrc)
	k.scripts[src] = spec
	return src
}

func (k *kit) factory(src string, opts script.Options, store script.Store, emit script.Emitter) (scriptEngine, error) {
	k.engMu.Lock()
	spec := k.scripts[src]
	k.engMu.Unlock()
	if spec == nil {
		return nil, fmt.Errorf("unknown fake script %q", src)
	}
	k.clock.Elapse(spec.loadCost)
	if spec.loadErr != nil {
		return nil, spec.loadErr
	}
	e := &fakeEngine{src: src, spec: spec, kit: k, out: emit, store: store}
	k.engMu.Lock()
	k.engines = append(k.engines, e)
	k.engMu.Unlock()
	return e, nil
}

// engineOf returns the most recent engine built from src, or fails.
func (k *kit) engineOf(src string) *fakeEngine {
	k.t.Helper()
	for i := len(k.engines) - 1; i >= 0; i-- {
		if k.engines[i].src == src {
			return k.engines[i]
		}
	}
	k.t.Fatalf("no engine was built from %s", src)
	return nil
}

// enginesOf returns every engine built from src, oldest first.
func (k *kit) enginesOf(src string) []*fakeEngine {
	var out []*fakeEngine
	for _, e := range k.engines {
		if e.src == src {
			out = append(out, e)
		}
	}
	return out
}

// pump runs the closures queued on the inbox, in order, until it is empty. It is
// the whole run loop, minus ticks.
func (rt *WorldScriptRuntime) pump() {
	for {
		select {
		case f := <-rt.inbox:
			f()
		default:
			return
		}
	}
}

func (k *kit) pump() { k.rt.pump() }

// await runs a request that waits on the loop (rt.call) and pumps the inbox until
// it is answered. The helper goroutine only enqueues and waits; every closure runs
// here. The deadline is a failure guard, never a way to wait for something.
func (k *kit) await(request func() error) error {
	k.t.Helper()
	done := make(chan error, 1)
	go func() { done <- request() }()
	guard := time.After(5 * time.Second)
	for {
		select {
		case err := <-done:
			return err
		case f := <-k.rt.inbox:
			f()
		case <-guard:
			k.t.Fatal("request was never answered by the runtime")
		}
	}
}

// advance moves the fake clock forward by d the way real time would pass: the
// runtime's ticker fires every TickCheck and each tick is handled on this
// goroutine before the next is delivered. Queued inbox work runs afterwards.
func (k *kit) advance(d time.Duration) {
	k.t.Helper()
	k.pump() // whatever was queued happened "before" this time passed
	done := make(chan struct{})
	go func() { k.clock.Advance(d); close(done) }()
	for {
		select {
		case now := <-k.ticker.C():
			k.rt.tick(now)
		case <-done:
			k.pump()
			return
		}
	}
}

// --- fixtures ---------------------------------------------------------------------

// join puts user in roomID and runs the runtime until it has handled it.
func (k *kit) join(roomID int, user string) WorldSubscription {
	k.t.Helper()
	k.nextSess++
	sub := k.hub.Join(context.Background(), roomID, 1000+k.nextSess, kitUsers[user], user)
	k.t.Cleanup(sub.Cancel)
	k.pump()
	return sub
}

// joinSession puts a real WorldSession for the member (user id) in roomID, through
// JoinRoom, and runs the runtime until it has handled it.
func (k *kit) joinSession(roomID, userID int) (*WorldSession, WorldSubscription) {
	k.t.Helper()
	s := k.sessionFor(userID)
	sub, err := s.JoinRoom(context.Background(), roomID)
	if err != nil {
		k.t.Fatal(err)
	}
	k.t.Cleanup(sub.Cancel)
	k.pump()
	return s, sub
}

// leave cancels sub and runs the runtime until it has handled it.
func (k *kit) leave(sub WorldSubscription) {
	sub.Cancel()
	k.pump()
}

// say has a member speak in the room.
func (k *kit) say(roomID int, user, text string) {
	k.hub.Publish(WorldMessage{RoomID: roomID, UserID: kitUsers[user], Username: user, Body: text, Timestamp: k.clock.Now()})
	k.pump()
}

// use queues verb on an item through the runtime's UseItem and runs the loop until
// it has handled it. UseItem only queues, so the error is the queueing error
// (ErrScriptBusy for a full inbox); what the loop tells the invoker arrives as a
// system line (see systemLines). The session-level checks (presence, scripted,
// verb known) are tested through WorldSession.UseItem instead.
func (k *kit) use(roomID, itemID int, actor, verb string, args ...string) error {
	k.t.Helper()
	item := WorldItem{ID: itemID, Name: fmt.Sprintf("item-%d", itemID)}
	if it := k.store.item(itemID); it != nil {
		item = *it
	}
	err := k.rt.UseItem(roomID, item, actor, verb, args)
	k.pump()
	return err
}

func (k *kit) check(source string) error {
	k.t.Helper()
	_, err := k.checkVerbs(source)
	return err
}

// checkVerbs is check plus the verbs the source declares.
func (k *kit) checkVerbs(source string) ([]string, error) {
	k.t.Helper()
	var verbs []string
	err := k.await(func() (err error) {
		verbs, err = k.rt.CheckSource(context.Background(), source)
		return err
	})
	return verbs, err
}

func (k *kit) examine(roomID, itemID int, actor string) {
	k.rt.Examine(roomID, itemID, actor)
	k.pump()
}

// logOf is an object's author log.
func (k *kit) logOf(kind string, id int) string {
	return joinLines(k.rt.ScriptLog(kind, id))
}

func joinLines(lines []string) string { return strings.Join(lines, "\n") }

// occupied reports whether the runtime currently holds roomID's scripts.
func (k *kit) active(roomID int) bool {
	_, ok := k.rt.rooms[roomID]
	return ok
}

// objects is how many scripted objects the runtime holds for roomID.
func (k *kit) objects(roomID int) int { return len(k.rt.rooms[roomID]) }

// --- observing output ----------------------------------------------------------------

// drain (world_hub_ignore_test.go) reads, without blocking, everything queued on
// a subscription's Events channel.

// scriptLines drains sub and renders only what scripts said: "[name]: text" for
// say, the verbatim body for emotes and whispers. The runtime's own system lines
// (see systemLines) are not script output and are left out.
func scriptLines(sub WorldSubscription) []string {
	var out []string
	for _, m := range drain(sub.Events) {
		if !m.fromScript || isSystemLine(m) {
			continue
		}
		if m.Kind == WorldEventSay {
			out = append(out, m.Username+": "+m.Body)
		} else {
			out = append(out, m.Body)
		}
	}
	return out
}

// systemLines drains sub and renders only the runtime's own lines (not script
// output): emotes with no speaker and no source item, which UseItem uses to
// report what only the run loop can see.
func systemLines(sub WorldSubscription) []string {
	var out []string
	for _, m := range drain(sub.Events) {
		if isSystemLine(m) {
			out = append(out, m.Body)
		}
	}
	return out
}

func isSystemLine(m WorldMessage) bool {
	return m.fromScript && m.Kind == WorldEventEmote && m.Username == "" && m.SourceItemID == 0
}

// speak emits n distinct lines through out: a handler that says a lot.
func speak(out script.Emitter, n int) {
	for i := 1; i <= n; i++ {
		out.Say(fmt.Sprintf("line %d", i))
	}
}

var errPlain = errors.New("plain script error")

func timeoutErr() error { return fmt.Errorf("handler: %w", script.ErrTimeout) }
