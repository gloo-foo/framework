package gloo

// Option is one setting of a command whose settings are an F.
//
//   - O1: A value that is not an option of the command does not compile. That
//     covers a file operand, a string and an option of another command.
//
// A command names its own options, and takes them in place of ...any. Its settings
// are an exported type with unexported fields:
//
//	type Option = gloo.Option[Settings]
//
//	type Settings struct{ lines HeadLines }
//
//	func (n HeadLines) Configure(s Settings) Settings { s.lines = n; return s }
//
//	func Head(options ...Option) gloo.Command[[]byte, []byte] {
//		s := gloo.Configure(Settings{lines: 10}, options...)
//		return patterns.Head[[]byte](patterns.Count(s.lines))
//	}
type Option[F any] interface {
	// Configure returns settings with this option set.
	Configure(settings F) F
}

// Configure returns the settings of a command.
//
//   - O2: The result is defaults with each option applied in the order given, so a
//     later option replaces an earlier one.
//   - O3: Without options, the result is defaults.
//   - O4: A nil option has no effect.
func Configure[F any](defaults F, options ...Option[F]) F {
	settings := defaults
	for _, option := range options {
		if option != nil {
			settings = option.Configure(settings)
		}
	}

	return settings
}
