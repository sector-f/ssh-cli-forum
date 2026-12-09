package shell

import (
	"context"
	"strings"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

func (sh *shell) showSettings() {
	sh.addOutput("Time zone: " + sh.user.Timezone)
	if sh.user.Bio == "" {
		sh.addOutput("Bio: none. Type 'config bio' to write one.")
		return
	}
	sh.addOutput("Bio:")
	sh.addOutput(sh.user.Bio)
}

func (sh *shell) writeBio(ctx context.Context) {
	sh.addOutput("Write your bio. An empty bio removes your current one.")
	bio, ok := sh.readBody(ctx, "save", service.MaxBioLength)
	if !ok {
		sh.addOutput("Cancelled.")
		return
	}
	if err := sh.session.SetBio(ctx, bio); err != nil {
		sh.fail(err)
		return
	}
	if strings.TrimSpace(bio) == "" {
		sh.addOutput("Bio removed.")
		return
	}
	sh.addOutput("Bio saved.")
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
