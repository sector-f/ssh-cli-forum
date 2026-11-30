package service

import "context"

// ScriptAdminStore is what script administration needs from persistence. It is
// deliberately narrow: forumctl, a separate process that opens only the
// database, builds a ScriptAdmin over it, and so does the running server.
type ScriptAdminStore interface {
	GetWorldScriptControl(ctx context.Context) (enabled bool, epoch int64, err error)
	SetWorldScriptingEnabled(ctx context.Context, enabled bool) error
	BumpWorldScriptEpoch(ctx context.Context) (int64, error)
}

// ScriptingStatus is the server-wide scripting state.
type ScriptingStatus struct {
	Enabled bool
	// Epoch counts out-of-process changes to script state. A running server
	// reloads its loaded rooms whenever it sees it change.
	Epoch int64
}

// ScriptAdmin provides the administrator's scripting controls. Changes are made
// in the database; running servers pick them up through their control poll (once
// per tick), so nothing needs restarting. Authorization is the caller's job:
// forumctl runs with database access, and the TUI session methods check the
// admin capability before calling it.
type ScriptAdmin struct {
	store ScriptAdminStore
}

func NewScriptAdmin(store ScriptAdminStore) *ScriptAdmin { return &ScriptAdmin{store: store} }

// Status reads the switch and the epoch.
func (a *ScriptAdmin) Status(ctx context.Context) (ScriptingStatus, error) {
	enabled, epoch, err := a.store.GetWorldScriptControl(ctx)
	return ScriptingStatus{Enabled: enabled, Epoch: epoch}, err
}

// SetEnabled switches scripting on or off for the whole server and bumps the
// epoch, so that a server that sees only the epoch (a poll that happened between
// an off and an on) still reloads.
func (a *ScriptAdmin) SetEnabled(ctx context.Context, enabled bool) error {
	if err := a.store.SetWorldScriptingEnabled(ctx, enabled); err != nil {
		return err
	}
	_, err := a.store.BumpWorldScriptEpoch(ctx)
	return err
}
