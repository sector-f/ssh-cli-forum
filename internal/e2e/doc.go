// Package e2e holds the few tests that need the whole stack at once: the real Lua
// engine, a real SQLite database, and the hub and script runtime wired together
// behind real WorldSessions. They show what no fake can: that a hostile item name
// cannot forge a chat line, that a real timeout or memory violation trips the
// breaker and the database remembers, that a second service started on the same
// database file sees what the first one stored, and that a change made through a
// second database handle (what forumctl does) reaches a running service.
//
// Keep this suite small. Behaviour that can be shown with fakes belongs in
// internal/service (the kit: fakeStore, fakeEngine, a fake clock), and SQL rules
// belong in internal/storage/sqlite as store-level tests. The harness uses only
// exported APIs, seeds members with Store.CreateInvite and Store.CreateUser, and
// never sleeps: it waits with WorldService.Sync and moves time with clock.Fake.
package e2e
