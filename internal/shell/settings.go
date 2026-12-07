package shell

import "context"

func (sh *shell) showSettings() {
	sh.addOutput("Time zone: " + sh.user.Timezone)
}

func (sh *shell) setTimezone(ctx context.Context, args []string) {
	if err := sh.session.SetTimezone(ctx, args[0]); err != nil {
		sh.fail(err)
		return
	}
	if err := sh.refreshActor(ctx); err != nil {
		sh.fail(err)
		return
	}
	sh.addOutput("Times are now shown in " + sh.user.Timezone + ".")
}
