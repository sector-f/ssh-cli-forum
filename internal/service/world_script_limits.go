package service

import "github.com/sector-f/ssh-cli-forum/internal/script"

// ScriptLimits is every number a member needs to know about what a script may do,
// read from the same defaults the runtime and the engine use, so that the help
// text can never drift from the code.
type ScriptLimits struct {
	Runtime        WorldScriptConfig // the runtime's defaults (timeouts, throttles, caps)
	Engine         script.Limits     // the engine's defaults (memory, sizes)
	MaxSourceBytes int               // longest script source that can be saved
}

// DefaultScriptLimits returns the limits of a server running with default
// configuration.
func DefaultScriptLimits() ScriptLimits {
	return ScriptLimits{
		Runtime:        WorldScriptConfig{}.withDefaults(),
		Engine:         script.DefaultLimits(),
		MaxSourceBytes: WorldScriptMaxLength,
	}
}
