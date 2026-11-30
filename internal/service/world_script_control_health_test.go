package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A control poll that cannot read the database fails open (scripts keep running)
// but is not silent: one log line when it starts failing, one when it recovers, and
// the failure shows in the scripting status while it lasts.

// healthKit is controlKit with the runtime's log captured. The run loop is the
// pump on the test's own goroutine, so the slice needs no lock.
func healthKit(t *testing.T) (*kit, *[]string, string) {
	t.Helper()
	var logs []string
	k := newKit(t, func(c *WorldScriptConfig) {
		c.MinTick = time.Second
		c.Logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	})
	k.store.addRoom(ctlRoom, "Workshop", kitAlice)
	src := k.script(&fakeScript{tick: 1})
	k.store.addItem(ctlRoom, 10, "clock", kitBob, src)
	return k, &logs, src
}

func TestAFailingControlPollIsLoggedOnceAndItsRecoveryOnce(t *testing.T) {
	k, logs, _ := healthKit(t)
	k.join(ctlRoom, "alice")
	boom := errors.New("database is locked")

	k.store.setControlError(boom)
	failedAt := k.clock.Now().Add(time.Second)
	for range 8 { // many ticks, each of which polls and fails
		k.advance(time.Second)
	}
	if len(*logs) != 1 || !strings.Contains((*logs)[0], "control poll failed") || !strings.Contains((*logs)[0], "database is locked") {
		t.Fatalf("log after 8 failing ticks = %q, want exactly one failure line", *logs)
	}
	since, err := k.rt.controlHealth()
	if !since.Equal(failedAt) || !errors.Is(err, boom) {
		t.Fatalf("controlHealth = %v, %v; want since %v and the error", since, err, failedAt)
	}

	// The database answers again, but the runtime has not polled yet: an
	// administrator's status (which reads the record itself) still shows the outage.
	k.store.setControlError(nil)
	status, err := k.sessionFor(kitDave).ScriptingStatus(context.Background())
	if err != nil || !status.ControlFailingSince.Equal(failedAt) || status.ControlError != "database is locked" {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if text := status.String(); !strings.Contains(text, "control poll has been failing since") || !strings.Contains(text, "database is locked") {
		t.Fatalf("status text = %q", text)
	}

	for range 3 {
		k.advance(time.Second)
	}
	if len(*logs) != 2 || !strings.Contains((*logs)[1], "recovered") {
		t.Fatalf("log after recovery = %q, want one recovery line", *logs)
	}
	if since, err := k.rt.controlHealth(); !since.IsZero() || err != nil {
		t.Fatalf("controlHealth after recovery = %v, %v", since, err)
	}
	status, _ = k.sessionFor(kitDave).ScriptingStatus(context.Background())
	if !status.ControlFailingSince.IsZero() || strings.Contains(status.String(), "WARNING") {
		t.Fatalf("status after recovery = %+v", status)
	}

	// A second outage is a new story, logged once more.
	k.store.setControlError(boom)
	k.advance(time.Second)
	k.advance(time.Second)
	if len(*logs) != 3 || !strings.Contains((*logs)[2], "control poll failed") {
		t.Fatalf("log after a second outage = %q", *logs)
	}
}

// While the poll fails nothing changes (a switch-off made meanwhile is not heard);
// after it recovers the change is applied.
func TestControlPollResumesApplyingChangesAfterAnOutage(t *testing.T) {
	k, _, src := healthKit(t)
	k.join(ctlRoom, "alice")
	k.advance(2 * time.Second)
	if eventCount(k, src) == 0 {
		t.Fatal("setup: the script did not run")
	}

	k.store.setControlError(errors.New("database is locked"))
	k.store.setControl(false, 0) // an administrator switches scripting off meanwhile
	before := eventCount(k, src)
	k.advance(3 * time.Second)
	if k.rt.scriptingOff() || k.objects(ctlRoom) != 1 || eventCount(k, src) <= before {
		t.Fatal("the failing poll stopped the scripts (it must fail open)")
	}

	k.store.setControlError(nil)
	k.advance(time.Second)
	if !k.rt.scriptingOff() || k.objects(ctlRoom) != 0 {
		t.Fatal("the switch-off was not applied once the poll recovered")
	}
}
