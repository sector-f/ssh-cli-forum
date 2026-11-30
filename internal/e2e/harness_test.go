package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sector-f/ssh-cli-forum/internal/clock"
	"github.com/sector-f/ssh-cli-forum/internal/service"
	"github.com/sector-f/ssh-cli-forum/internal/storage/sqlite"
)

// world is a real store + hub + script runtime driven by a fake clock. Members:
// 1 alice (owns the room), 2 bob, 3 carol, 4 dave (administrator).
type world struct {
	t     *testing.T
	path  string
	store *sqlite.Store
	svc   *service.WorldService
	clock *clock.Fake
	ctx   context.Context
	room  service.WorldRoom

	alice, bob, carol, dave *service.WorldSession
}

func newWorld(t *testing.T, tweak ...func(*service.WorldScriptConfig)) *world {
	t.Helper()
	path := filepath.Join(t.TempDir(), "e2e.db")
	store := openStore(t, path)
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, u := range []struct{ name, role string }{
		{"alice", service.RoleMember}, {"bob", service.RoleMember}, {"carol", service.RoleMember}, {"dave", service.RoleAdmin},
	} {
		code := u.name + "-invite"
		if err := store.CreateInvite(ctx, code, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateUser(ctx, u.name, []byte(u.name), code, u.role); err != nil {
			t.Fatal(err)
		}
	}
	w := &world{t: t, path: path, store: store, ctx: ctx, clock: clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))}
	w.svc = w.startService(tweak...)
	w.alice, w.bob, w.carol, w.dave = w.svc.NewSession(1), w.svc.NewSession(2), w.svc.NewSession(3), w.svc.NewSession(4)
	room, err := w.alice.CreateRoom(ctx, "Workshop", "A room.")
	if err != nil {
		t.Fatal(err)
	}
	w.room = room
	return w
}

func openStore(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// startService starts a runtime on the world's store and clock. Calling it again
// gives a second service over the same database, as after a server restart.
func (w *world) startService(tweak ...func(*service.WorldScriptConfig)) *service.WorldService {
	cfg := service.WorldScriptConfig{
		Timeout: 500 * time.Millisecond,
		MinTick: time.Second, // so that `tick = 1` means once per fake second
		Clock:   w.clock,
	}
	for _, f := range tweak {
		f(&cfg)
	}
	svc := service.NewWorldServiceWithConfig(w.store, w.store, cfg)
	w.t.Cleanup(svc.Close)
	return svc
}

// advance moves the fake clock by d and waits for the runtime to finish everything
// that did (the sync before the step makes a freshly loaded script schedule its
// first tick from the time the test sees).
func (w *world) advance(d time.Duration) {
	w.t.Helper()
	w.sync()
	w.clock.Advance(d)
	w.sync()
}

func (w *world) sync() { w.t.Helper(); syncSvc(w.t, w.ctx, w.svc) }

func syncSvc(t *testing.T, ctx context.Context, svc *service.WorldService) {
	t.Helper()
	if err := svc.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
}

// item places an item as bob and programs it.
func (w *world) item(name, source string) service.WorldItem { return w.itemAs(w.bob, name, source) }

func (w *world) itemAs(owner *service.WorldSession, name, source string) service.WorldItem {
	w.t.Helper()
	if err := owner.CreateItem(w.ctx, w.room.ID, name, "A scripted thing."); err != nil {
		w.t.Fatal(err)
	}
	slug := service.Slugify(name)
	if err := owner.SetItemScript(w.ctx, w.room.ID, slug, source, true); err != nil {
		w.t.Fatalf("SetItemScript(%s): %v", name, err)
	}
	item, err := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, slug)
	if err != nil {
		w.t.Fatal(err)
	}
	return item
}

func (w *world) join(s *service.WorldSession) service.WorldSubscription {
	w.t.Helper()
	sub, err := s.JoinRoom(w.ctx, w.room.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(sub.Cancel)
	return sub
}

func (w *world) say(s *service.WorldSession, text string) {
	w.t.Helper()
	if err := s.Say(w.ctx, w.room.ID, text); err != nil {
		w.t.Fatal(err)
	}
}

// drain returns, without blocking, everything queued on sub. After a sync that is
// everything the runtime has produced for it.
func drain(sub service.WorldSubscription) []service.WorldMessage {
	var got []service.WorldMessage
	for {
		select {
		case m, ok := <-sub.Events:
			if !ok {
				return got
			}
			got = append(got, m)
		default:
			return got
		}
	}
}

func mustFind(t *testing.T, msgs []service.WorldMessage, what string, match func(service.WorldMessage) bool) service.WorldMessage {
	t.Helper()
	for _, m := range msgs {
		if match(m) {
			return m
		}
	}
	t.Fatalf("did not receive %s; got %+v", what, msgs)
	return service.WorldMessage{}
}

func fromScriptLine(user, body string) func(service.WorldMessage) bool {
	return func(m service.WorldMessage) bool {
		return m.Kind == service.WorldEventSay && m.Username == user && m.Body == body
	}
}

// scriptLines returns the bodies of the lines the named script spoke or emoted.
func scriptLines(msgs []service.WorldMessage, name string) []string {
	var out []string
	for _, m := range msgs {
		if m.Username == "["+name+"]" || m.Username == name {
			out = append(out, m.Body)
		}
	}
	return out
}

func (w *world) scriptLog(slug string) string {
	w.t.Helper()
	lines, err := w.bob.ItemScriptLog(w.ctx, w.room.ID, slug)
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// counter reads a number a script kept with self:set.
func (w *world) counter(item service.WorldItem, key string) int {
	w.t.Helper()
	v, ok, err := w.store.GetWorldObjectState(w.ctx, service.WorldOwnerItem, item.ID, key)
	if err != nil {
		w.t.Fatal(err)
	}
	n := 0
	if ok {
		for _, c := range v {
			n = n*10 + int(c-'0')
		}
	}
	return n
}

func (w *world) stored(slug string) service.WorldItem {
	w.t.Helper()
	item, err := w.store.GetWorldItemBySlug(w.ctx, w.room.ID, slug)
	if err != nil {
		w.t.Fatal(err)
	}
	return item
}
